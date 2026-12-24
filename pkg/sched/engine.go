// engine.go is schedd's wake/park engine: the code that turns a policy decision
// (admit this wake, park that idle instance) into a vmmd RPC plus the single
// authoritative write to the `instances` table. It sits between the pure
// selectors (reaper.go, admission.go) and the microVM (vmmclient.go).
//
// Ownership rules it enforces (CLAUDE.md):
//   - schedd is the ONLY writer to `instances` — every transition goes through
//     e.transition, which validates the state-machine edge (state.CanTransition)
//     before writing.
//   - imaged is the ONLY writer to `snapshots` — a park writes the blob via vmmd
//     then hands the row off with a snapshot_written notification (ADR-018); the
//     engine never inserts a snapshot row itself.
//   - the admission ledger is the single choke point for invariants §6.2-1/2 —
//     nothing boots a VM without an Admit first.

package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/functionlifetime"
	"github.com/onebox-faas/faas/pkg/hostport"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/privatenetwork"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/whycopy"
	"github.com/onebox-faas/faas/pkg/wire"
)

// appPlacementChange is the app_changed payload emitted when the scheduler
// claims or moves an app. The fields are UUIDs and a closed-set kind, so no
// value here can be hostile — but it is encoded rather than formatted so the
// codebase has exactly one way to build a notification payload.
type appPlacementChange struct {
	Kind     string `json:"kind"`
	AppID    string `json:"app_id"`
	NodeID   string `json:"node_id,omitempty"`
	FromNode string `json:"from_node,omitempty"`
	ToNode   string `json:"to_node,omitempty"`
}

// vmmd RPC deadlines (spec §6.1). Centralised here — not in VMMClient —
// because the same client serves every RPC and each has a different
// spec budget. The values are not configurable; they are spec §6.1, not
// operator preference.
const (
	// WakingTimeout is the §6.1 budget for WAKING: "≤ 5s → fall back to
	// cold-boot". 6s = 5s spec + 1s vmmd round trip. The watchdog
	// (commit 3) trips on this same number independently — both stay
	// within ±1s of each other so the watchdog catches a row that
	// sneaks in just before the deadline here.
	WakingTimeout = 6 * time.Second

	// ColdBootTimeout is the §6.1 budget for COLD_BOOTING: "≤ 30s →
	// FAILED". 35s absorbs the vmmd round trip plus jailer setup.
	ColdBootTimeout = 35 * time.Second

	// DestroyTimeout guards the best-effort Destroy calls in the error
	// paths (Wake failed mid-boot, Evict). A hung destroy leaks at
	// worst a stale jail cgroup for 10s — acceptable vs. leaking
	// forever if Firecracker is wedged.
	DestroyTimeout = 10 * time.Second

	// SnapshotTimeout is the budget for the two snapshot-capture RPCs
	// in snapshotAndPark (WarmSnapshot, PauseAndSnapshot). 25s =
	// SnapshotSweepBudget (the §6.1 SNAPSHOTTING budget the watchdog
	// sweeps on, watchdog.go) + 5s vmmd round trip, mirroring how
	// ColdBootTimeout (35s) sits above ColdBootSweepBudget (30s). The
	// engine deadline stays ABOVE the sweep budget so the watchdog
	// still trips first on a row that stalls without the RPC failing.
	//
	// These calls had no deadline at all. DialVMM's godoc states the
	// contract — "per-call deadlines live at the engine call site" —
	// and these two were the sites that never got one. On 2026-09-03 a
	// PauseAndSnapshot blocked in grpc waitOnHeader for 10+ minutes and
	// took the whole scheduler down with it: handleNotification calls
	// Prime synchronously, and Prime → snapshotAndPark → PauseAndSnapshot
	// runs on the same goroutine as the reaper, cron and watchdog ticks
	// (one select in Loop.run). schedd stayed `active` and answered
	// /metrics while doing no work at all.
	SnapshotTimeout = 25 * time.Second

	// SnapshotBudgetBase and SnapshotBudgetPerGB scale the snapshot
	// budget with the instance's memory, because that is what a
	// snapshot writes. One fixed budget cannot serve the plan range:
	// Free is 128 MB and Scale is 1024 MB, an 8x spread, so any single
	// number is either too tight for Scale or uselessly loose for Free.
	//
	// SnapshotTimeout (25s, flat) shipped first and was measured too
	// tight: on 2026-09-03 a 1024 MB prime cold-booted fine in 9s
	// ("wake ok") and then failed at exactly 25s in PauseAndSnapshot,
	// so no deployment could reach `live`. Base covers the fixed
	// pause/serialise/fsync overhead; PerGB covers the memory write.
	//
	// PerGB is sized for a REMOTE upload, not a local write. vmmd runs
	// with FAAS_STORAGE_BACKEND=oci and FAAS_OCI_REGISTRY=https://ghcr.io,
	// so a park pushes a RAM-sized blob to a public registry: the
	// snapshots table holds 47 rows averaging 474 MB with a 1024 MB max.
	// The first cut (30s/GB) assumed local disk and failed every Scale
	// park at exactly its budget — snapshot_ms 45001 against budget_ms
	// 45000 — which blocked every deployment from reaching `live`.
	//
	// Those 47 rows are the evidence this is survivable rather than
	// wedged: 1 GB snapshots DID complete here, before #1288 added the
	// first deadline. Until then PauseAndSnapshot had none at all, so
	// they were free to take as long as the upload needed. The bug
	// #1288 fixed was real — an unbounded RPC wedged the whole
	// scheduler — but the budget it introduced was sized for the wrong
	// storage backend.
	//
	// A 195s park at Scale is tolerable because parking is background
	// work: no customer request waits on it, and ADR-005 makes the
	// snapshot a cache rather than truth, so a park that loses its race
	// costs a cold boot on the next wake, not an outage. The real fix
	// is to stop holding the instance through the upload — capture
	// locally, then push asynchronously — which is a design change, not
	// a constant.
	//
	// CORRECTION. Raising this was the wrong lever and the evidence said
	// so all along: at 25s, 45s, 195s and 615s the capture consumed the
	// budget EXACTLY (snapshot_ms 615001 vs budget_ms 615000 on the last
	// one). A slow upload would have completed at some size. Something
	// that always burns exactly what it is given is not slow — it never
	// finishes.
	//
	// Corroborating: three SIGQUIT dumps caught vmmd with ZERO in-flight
	// gRPC handlers while schedd blocked in waitOnHeader, i.e. schedd
	// never received response headers and vmmd was not running the
	// handler. #1294's router-refresh cancellation was a real and
	// separate bug that muddied earlier readings, but removing it did
	// not make the capture complete.
	//
	// So this is back to a modest value. 600s/GB left every park pinning
	// an instance for ten minutes before failing — strictly worse than
	// the original. 60s/GB covers a plausible local capture plus
	// overhead without holding a slot for minutes on a call that is not
	// going to return.
	//
	// The open bug is tracked separately: PauseAndSnapshot does not
	// reach or does not return from vmmd's handler. That is where the
	// next investigation belongs, NOT here.
	//
	// Superseded rationale kept for the trail:
	// 180s/GB was still short. Re-measured on a QUIET fleet after #1294
	// removed the router-refresh cancellation that had been confounding
	// every earlier reading: snapshot_ms 195000 against budget_ms
	// 195000, DeadlineExceeded, no cancellation error. So a 1 GB park
	// genuinely needs more than 3.25 minutes here — under 5.4 MB/s to
	// ghcr.io, which is plausible for a registry push that also has to
	// digest and commit the blob.
	//
	// 600s/GB puts Scale at ~10 minutes. Deliberately generous: the
	// cost of overshooting is that a genuinely wedged park holds one
	// instance longer, while the cost of undershooting is that NO
	// deployment ever reaches `live`, which is where this fleet has
	// been. The watchdog exemption tracks SnapshotBudgetFor, so the
	// sweep still will not kill a capture that is legitimately running.
	//
	// The true duration is still unmeasured: schedd's deadline
	// propagates to vmmd and aborts the upload, so no run has been
	// allowed to finish. The right answer is to stop holding the
	// instance through the upload at all — capture locally, push
	// asynchronously — and then this constant only has to cover the
	// local capture. Until that lands, snapshot_ms on a SUCCESSFUL park
	// is the number to tighten against.
	SnapshotBudgetBase  = 15 * time.Second
	SnapshotBudgetPerGB = 60 * time.Second
)

// SnapshotBudgetFor returns the wall-clock budget for one instance's
// snapshot memory capture. ramMB <= 0 (unknown row) falls back to the flat
// SnapshotTimeout so a missing value never yields a zero deadline,
// which would cancel the RPC instantly. A capture that also publishes the
// instance's private drive gets SnapshotCaptureBudget instead.
func SnapshotBudgetFor(ramMB int) time.Duration {
	if ramMB <= 0 {
		return SnapshotTimeout
	}
	return SnapshotBudgetBase + time.Duration(float64(SnapshotBudgetPerGB)*(float64(ramMB)/1024.0))
}

// LayerVerifier checks that a cold-boot layer's signature is
// valid. The local interface keeps pkg/sched decoupled from
// pkg/cosign (the verifier impl); the production wiring is
// *cosign.LocalVerifier, constructed in cmd/schedd/main.go.
//
// Returning *api.Problem with code=sig_invalid means "refuse to
// boot this layer" — the engine transitions the deployment to
// DeployFailed and returns 503 to gatewayd-internal. Any other error is a
// transient I/O failure; the caller decides whether to retry.
type LayerVerifier interface {
	Verify(ctx context.Context, layerKey, sigKey string) error
}

// bootTimeout returns the §6.1 budget for a vmmd call when the row is
// in the given state. Unknown states get the cold-boot budget
// (conservative); never returns zero.
//
// This is the production table and the only thing that ships: see
// Engine.budgetFor for the test-only override and why it does not make
// these numbers operator-configurable.
func bootTimeout(s state.State) time.Duration {
	switch s {
	case state.StateWaking:
		return WakingTimeout
	case state.StateColdBooting:
		return ColdBootTimeout
	default:
		return ColdBootTimeout
	}
}

// prefixesToCIDRStrings (ADR-031 + ADR-032) flattens
// state.App.EgressAllowlist (netip.Prefix) into the wire-shape vmmd
// expects ([]string). The empty input returns nil so the proto carries
// an empty list (no allowlist rule emitted). apid's PUT already
// ParsePrefix'd each entry and the apps.egress_allowlist cidr[] DB
// trigger (`apps_egress_allowlist_cidr`, migration 00033) accepts both
// v4 and v6 — every Prefix here is a valid v4 OR v6 — String()
// round-trips through the same parser on the other side
// (vmmdgrpc.proto -> fcvm.WakeRequest -> pkg/fcvm.Wake ->
// netip.ParsePrefix at manager.go, which fails closed). The
// per-family partition happens at the renderer.
func prefixesToCIDRStrings(prefixes []netip.Prefix) []string {
	if len(prefixes) == 0 {
		return nil
	}
	out := make([]string, len(prefixes))
	for i, p := range prefixes {
		out[i] = p.String()
	}
	return out
}

// privateNetworkCIDRsFor is the scheduler's fail-closed projection of the
// attachment intent. Pending and error rows intentionally return nil, so a
// connector outage can never accidentally widen a guest's network policy.
// The runtime attachment store is optional for legacy/local state adapters.
type privateNetworkProjection struct {
	CIDRs         []string
	AllowedCIDRs  []string
	FirewallRules []api.PrivateNetworkFirewallRule
	NetworkID     string
	Address       string
}

func (e *Engine) privateNetworkProjection(ctx context.Context, app state.App) privateNetworkProjection {
	store, ok := e.store.(state.AppPrivateNetworkAttachmentStore)
	if !ok {
		return privateNetworkProjection{}
	}
	attachment, err := store.GetAppPrivateNetworkAttachment(ctx, app.AccountID, app.ID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			if e.log != nil {
				e.log.Warn("sched: private network attachment lookup failed; keeping traffic blocked", "app_id", app.ID, "err", err)
			}
		}
		return privateNetworkProjection{}
	}
	if attachment.Status != api.PrivateNetworkAttachmentStatusReady {
		return privateNetworkProjection{}
	}
	projection := privateNetworkProjection{
		CIDRs:        prefixesToCIDRStrings(attachment.CIDRs),
		AllowedCIDRs: prefixesToCIDRStrings(attachment.AllowedCIDRs),
	}
	// A row in private_networks marks this as Gregale-owned. External
	// provider attachments retain the existing route-only projection.
	if !api.PrivateNetworkFabricEnabled() {
		return projection
	}
	privateStore, ok := e.store.(state.PrivateNetworkStore)
	if !ok {
		return projection
	}
	network, err := privateStore.GetPrivateNetwork(ctx, app.AccountID, attachment.NetworkID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) && e.log != nil {
			e.log.Warn("sched: private network lookup failed; keeping attachment fail-closed", "app_id", app.ID, "network_id", attachment.NetworkID, "err", err)
			return privateNetworkProjection{}
		}
		return projection
	}
	if network.Status != "" && network.Status != api.PrivateNetworkStatusReady {
		return privateNetworkProjection{}
	}
	allowed, err := privatenetwork.MergePolicyCIDRs(network.AllowedCIDRs, attachment.AllowedCIDRs, attachment.CIDRs)
	if err != nil {
		if e.log != nil {
			e.log.Warn("sched: private network policy invalid; keeping attachment disconnected", "app_id", app.ID, "err", err)
		}
		return privateNetworkProjection{}
	}
	projection.AllowedCIDRs = prefixesToCIDRStrings(allowed)
	address, err := privateStore.AllocatePrivateNetworkAddress(ctx, app.AccountID, attachment.NetworkID, "app", app.ID)
	if err != nil {
		if e.log != nil {
			e.log.Warn("sched: private network address lookup failed; keeping Gregale attachment disconnected", "app_id", app.ID, "network_id", attachment.NetworkID, "err", err)
		}
		return privateNetworkProjection{}
	}
	projection.NetworkID = attachment.NetworkID
	projection.Address = address.Address.String()
	projection.FirewallRules = clonePrivateNetworkFirewallRules(network.FirewallRules)
	return projection
}

func clonePrivateNetworkFirewallRules(in []api.PrivateNetworkFirewallRule) []api.PrivateNetworkFirewallRule {
	if len(in) == 0 {
		return nil
	}
	out := make([]api.PrivateNetworkFirewallRule, len(in))
	for i, rule := range in {
		out[i] = rule
		out[i].CIDRs = append([]string(nil), rule.CIDRs...)
		out[i].Ports = append([]string(nil), rule.Ports...)
	}
	return out
}

// privateNetworkCIDRsFor is retained for callers that only need the legacy
// route projection (and for source compatibility with existing tests).
func (e *Engine) privateNetworkCIDRsFor(ctx context.Context, app state.App) []string {
	return e.privateNetworkProjection(ctx, app).CIDRs
}

// staticEgressIPString (ADR-119) lifts a *netip.Addr into the
// dotted-quad string the vmmd AppSpec.static_egress_ip field
// expects. nil = no static pin → empty string. The shape is
// validated upstream by apid (family=4, non-reserved) so the
// engine can trust whatever lands in apps.static_egress_ip
// without re-parsing.
func staticEgressIPString(ip *netip.Addr) string {
	if ip == nil {
		return ""
	}
	return ip.String()
}

// deploymentStaticEgressIP pins the app's static egress IP (ADR-119) only for
// a production-lane deployment. A stage leaves through the shared egress pool,
// so a partner allowlist for production's address never accepts stage traffic.
// A pin kept after the account left a plan that allows static egress is
// inactive (ADR-20261128090000); vmmd's intent read applies the same rule.
func deploymentStaticEgressIP(app state.App, dep state.Deployment, plan api.Plan) string {
	if !state.ProductionDeploymentScope(dep.Scope) {
		return ""
	}
	return staticEgressIPString(state.EffectiveStaticEgressIP(app, plan))
}

// startupDeadlineForApp resolves the readiness budget at the scheduler
// boundary. The manifest stores an optional customer override; zero inherits
// the plan default. Returning zero for an unknown plan preserves the vmmd
// default for legacy/test callers instead of inventing a budget here.
func startupDeadlineForApp(app state.App, plan api.Plan) int32 {
	if app.Manifest.StartupDeadlineS > 0 {
		return int32(app.Manifest.StartupDeadlineS)
	}
	limits, ok := api.LimitsFor(plan)
	if !ok || limits.DefaultStartupDeadlineS <= 0 {
		return 0
	}
	return int32(limits.DefaultStartupDeadlineS)
}

// startupCPUBoostQuota mirrors VMMD's bounded startup profile so placement and
// the node ledger reserve the same temporary peak that cpu.max will enforce:
// one core, or the configured ceiling when it is higher. It never depends on
// the plan (ADR-20261109172421; the plan ceiling was one core on every plan).
func startupCPUBoostQuota(configured int) int {
	return max(configured, api.DefaultAppCPUMillicores)
}

// executionModeForApp resolves the manifest default before crossing the
// scheduler/vmmd boundary. Unknown persisted values fail safe to request mode,
// which still requires a listening server instead of bypassing readiness as a
// worker or job.
func executionModeForApp(app state.App) string {
	switch app.Manifest.ExecutionMode {
	case api.ExecutionModeService, api.ExecutionModeWorker, api.ExecutionModeJob:
		return app.Manifest.ExecutionMode
	default:
		return api.ExecutionModeRequest
	}
}

// Notifier is the pg_notify surface the engine needs. db.Notify (pool-backed)
// satisfies it via poolNotifier; tests inject a fake.
type Notifier interface {
	Notify(ctx context.Context, channel, payload string) error
}

// BrokerLagReader supplies broker-reported consumer lag / queue depth for an app.
type BrokerLagReader interface {
	BrokerLag(ctx context.Context, appID string) (int64, bool, error)
}

// Engine drives wakes and parks. It is safe for concurrent use: all mutation of
// one app's instances is serialised by a per-app lock so a Wake and a reaper
// Park for the same app never race the ledger or the state machine.
type Engine struct {
	// smokeRefusals throttles the refused-smoke diagnostic (smoke_refusal_log.go).
	smokeRefusals smokeRefusalThrottle
	// environmentBranchEgress caches deployments outside any contained
	// environment branch (ADR-20261031193635).
	environmentBranchEgress environmentBranchEgressCache
	validatorArtifactCheck  func(context.Context, string, string) error
	store                   state.Store
	ledger                  *NodeLedger
	// functionDestinationReleases keeps a failing function source's retries
	// from releasing its retired destination's reservation more than once.
	functionDestinationReleases releasedDestinations
	vmm                         RoutedVMM
	// cleanRecapture queues clean init snapshot recaptures instead of
	// capturing a used instance at park (ADR-20261115113000); nil captures.
	cleanRecapture cleanRecaptureSink
	notif          Notifier
	// notifyInPublication sends a wake's instance_changed from its RUNNING
	// publication (WithNotifyInPublication).
	notifyInPublication bool
	// asyncWakeFinalize runs a published boot's bookkeeping after the wake
	// answers (WithAsyncWakeFinalize, ADR-20261105090246); wakeFinalizers
	// counts the bookkeeping still running.
	asyncWakeFinalize atomic.Bool
	wakeFinalizers    wakeFinalizerSet
	fcVer             string // running Firecracker version — snapshots load only on a match (ADR-005)
	// capabilities holds a capability's background work while its platform
	// flag is off for the owning account (ADR-20261023115741); nil allows all.
	capabilities *capflags.Decider
	// idleLadderRelease decides quiet_pause_unbilled for an app's account
	// when idle_ladder_idle_out is on (ADR-20261107122928); nil holds none.
	idleLadderRelease func(platformflags.Subject) bool
	// quietPauseAfterMS overrides api.QuietPauseAfterMillis for the quiet
	// pause delay schedd asks vmmd for (runtime config quiet_pause_after_ms,
	// ADR-20261107122928 amendment 6); 0 keeps the default.
	quietPauseAfterMS atomic.Int64
	// profileCaptureMetrics records on-demand captures (ADR-1155); nil records nothing.
	profileCaptureMetrics *wire.ProfileCaptureMetrics
	capabilitySubjects    capabilitySubjects
	// sealCrashCaptures seals crash captures at the source (ADR-733,
	// remote storage backends).
	sealCrashCaptures bool
	// sealSnapshots seals park and warm snapshots at the source
	// (ADR-20261110210000 slice 3d-3, FAAS_SCHEDD_SEAL_SNAPSHOTS).
	sealSnapshots bool
	log           *slog.Logger
	// Protected by mu: RPCs may already be serving when NewLoop attaches it.
	serviceReconcileSubmit                         func(context.Context, string)
	environmentQualificationServiceURL             func(context.Context, string) (string, error)
	environmentQualificationServiceURLForTransport func(context.Context, string, api.ServiceBindingTransport) (string, error)
	// ops is the per-daemon Prometheus registry (issue #1059 /
	// ADR-127). e.ops.WakeFailure is the schedd-side emitter for
	// the wake-failure observability surface (cluster A commit 3
	// of the platform-observability mega-PR) — schedd emits
	// schedd_wake_failure_total{box, app, reason} from the
	// audit-reason strings on the vmm_boot_failed (engine.go:2123)
	// and record_runtime_failed (:2194) error branches. The
	// closed reason union lives at pkg/wire/metrics.go. ops is
	// nil-safe — nil is tolerated by KillStuck (skip the
	// counter increment) and by WakeFailure (nil receiver returns
	// nil, see pkg/wire/metrics.go).
	ops                *wire.OpsMetrics
	jobFlexibleMetrics *wire.JobFlexibleMetrics
	jobDispatchMetrics *wire.JobDispatchMetrics

	// wakeLimiter is the per-app + per-account admission-rate
	// throttle (ADR-099 PR-0 / ADR-080 Risk #1). nil is a no-op —
	// Allow* returns true — so unit tests that don't exercise the
	// rate-limit branch can skip the wire-up. Production
	// cmd/schedd wires NewWakeRateLimiter() so a runaway dispatch
	// fan-out (cron storm, jobs burst) cannot OOM the control
	// plane on cold-boot.
	wakeLimiter *WakeRateLimiter
	// verifier is the build-attestation verifier (ADR-038 / Tier 3
	// phase 3). Wired via WithVerifier after NewEngine returns;
	// nil means "skip verification" — kept for the unit tests
	// that never reach the wake site (the schedule-load and
	// watchdog tests exercise only Ledger + StateMachine). The
	// production path (cmd/schedd/main.go) fails to start if the
	// verifier is nil — see WithVerifier's doc.
	verifier LayerVerifier

	// audit is the IAM-4 seam for cold-boot characterization events
	// (ADR-051 PR-D review finding #6: "app.characterized audit
	// emission"). Distinct from pkg/sched/loop.go::Loop.audit, which
	// serves the cron-fired path; the wake-path emit lives here so
	// it sits next to the SetAppWorkloadClass call it accompanies.
	// nil opts out (no row written); production cmd/schedd wires the
	// same `audit.New(store, log, ops, "schedd")` instance Loop uses.
	audit *audit.Auditor

	// events is the wake-timeline fan-out (issue #517 / PR-C,
	// ADR-064). Sibling of audit — pkg/events.Platform drives the
	// canonical wake.* event vocabulary (queue_accepted, admitted,
	// boot_started, boot_completed, boot_failed, park_started,
	// park_completed, stalled) from the schedd wake path. nil opts
	// out (no row written); production cmd/schedd wires the same
	// `events.NewPlatform("schedd", store, log, ops, broadcaster)`
	// instance cmd/main.go uses.
	events *events.Platform

	// ownerNodeID is the durable Phase 2 / Gate A shard key this
	// schedd serves. Empty = legacy single-box posture (the
	// chooser is free to pick any active node). Non-empty =
	// choosePlacementLocked pins placement.NodeID to this id
	// and refuses to admit an app whose apps.node_id != owner.
	// Wired via WithOwnerNodeID after NewEngine; nil-safe so
	// pre-Phase-2 tests stay green.
	ownerNodeID string

	// publicAPIURL is this installation's public API, handed to workloads
	// as GREGALE_API_URL (WithPublicAPIURL). Empty leaves the SDK default.
	publicAPIURL string

	// workloadS3Endpoint and workloadS3Region are the public S3 API that
	// apps with a workload bucket grant reach (WithWorkloadS3).
	workloadS3Endpoint string
	workloadS3Region   string

	// tracer is the OTel Tracer that emits sched.wake + vmmd.create_*
	// spans (issue #555 PR-3). nil = no spans emitted (the OTel
	// SDK's noop fallback is a no-op cost). Wired via WithTracer
	// after NewEngine; tests stay span-less.
	tracer oteltrace.Tracer

	// livenessWindow is the per-deployment sliding-window
	// restart counter (issue #554 / ADR-078). DestroyForLivenessFailure
	// calls RecordRestart; on the Nth restart in the window the
	// same call flips the parent app to evicted_cold and emits the
	// instances.parked_liveness_exhausted audit row. nil is safe
	// (the window check is skipped; production cmd/schedd wires a
	// real tracker via WithLivenessWindow).
	livenessWindow *LivenessWindow
	// oomBackoff bounds the OOM kill loop of a release that OOMs on every
	// request (bug hunt H34).
	oomBackoff oomBackoff

	// jobLeaser (issue #1184 Workstream A / ADR-099) is the token-only
	// lease primitive that WakeJob + HandleJobExit
	// use to mint + release per-task leases. nil is tolerated by
	// the unit tests that don't exercise the job surface
	// (WakeJob returns ErrJobTaskAlreadyClaimed without touching
	// the leaser). Production cmd/schedd wires a real PgLeaser via
	// WithJobLeaser.
	jobLeaser JobLeaser
	ciJobs    *ciJobsRuntime
	// jobVmmClient is the vmmd gRPC surface for cold-booting
	// job-task VMs. nil means "unit-test mode" — WakeJob returns
	// a synthetic JobWakeResult without touching vmmd. Production
	// cmd/schedd wires the real client via WithJobVmmClient (M7).
	jobVmmClient jobVmmClient
	// jobExitWaiter supervises the guest job-exit receipt asynchronously so
	// the dispatch tick is never held open for the task's full runtime.
	jobExitWaiter JobExitWaiter
	// jobContext is the schedd lifecycle context used by exit supervisors.
	jobContext context.Context
	// jobExitWatches holds one key per claimed task attempt this process
	// supervises (jobExitWatchKey), so dispatch and the restart re-arm in
	// RearmJobExitWatches never wait on the same attempt twice.
	jobExitWatches sync.Map

	// rebalanceCooldownSeconds is the Tier A4 (ADR-064) cooldown
	// between two successful reassignments of the same app. Default
	// api.RebalanceCooldownSeconds = 60s; overridable via
	// FAAS_REBALANCE_COOLDOWN_SECONDS -> WithRebalanceConfig.
	// Stored on the Engine (not as a package-level constant) so
	// tests can drive a tighter window without polluting prod.
	rebalanceCooldownSeconds int
	// rebalanceMaxPerTick mirrors api.RebalanceMaxPerTickPerNode.
	// Default 50; overridable via FAAS_REBALANCE_MAX_PER_TICK ->
	// WithRebalanceConfig. The same per-engine-instance rationale
	// applies (no global state).
	rebalanceMaxPerTick int
	// ADR-421: notification and periodic sweeps share one bounded batch. The
	// cursor advances past refused apps so a large app cannot starve later ones.
	rebalanceMu     sync.Mutex
	rebalanceCursor string

	// migrateLiveMaxPerTick (Tier A5 / ADR-066) caps the
	// per-drain-event batch for live-instance migration. Default
	// api.MigrateLiveMaxPerTick = 10; overridable via
	// FAAS_MIGRATE_LIVE_MAX_PER_TICK -> WithMigrateLiveConfig.
	// Live-instance migration is more expensive than parked-
	// app rebalance (each migration spins up a new firecracker
	// VM on the new owner), so the cap is intentionally lower
	// than the parked-app rebalance cap.
	migrateLiveMaxPerTick int
	// migrateLiveLeaseSeconds (Tier A5 / ADR-066) is the per-
	// engine override for the lease window. Default
	// api.MigrateLiveLeaseSeconds = 90; overridable via
	// FAAS_MIGRATE_LIVE_LEASE_SECONDS -> WithMigrateLiveLeaseSeconds.
	// The lease bounds the four-phase handoff end-to-end so a
	// stuck-three-phase handoff surfaces as
	// outcome="lease_expired" rather than a hung goroutine.
	migrateLiveLeaseSeconds int

	// migratingWatchdogTickLimit (Tier A6 / ADR-067) caps the
	// per-tick migration-reconcile batch so a flood of stuck
	// state='migrating' rows from a single dead-owner event
	// does not monopolise the schedd's reconciliation loop.
	// Defaults to api.MigratingWatchdogTickLimit = 50; overridable
	// via FAAS_MIGRATING_WATCHDOG_TICK_LIMIT -> WithMigratingWatchdogTickLimit.
	// The cap is bounded so a runaway flip-loop never spikes
	// the loop into a 100% CPU loop on its own.
	migratingWatchdogTickLimit int
	// migratingWatchdogIntervalSeconds (Tier A6 / ADR-067) is
	// the per-tick cadence on which the migration-reconcile loop
	// runs. Default api.MigratingWatchdogIntervalSeconds = 1s,
	// overridable via FAAS_MIGRATING_WATCHDOG_INTERVAL_SECONDS ->
	// WithMigratingWatchdogIntervalSeconds. Each tick reconciles
	// up to migratingWatchdogTickLimit rows; an owner that died
	// mid-handoff surfaces as state='migrating' rows here that
	// are then either re-invited (active owner) or hard-deleted
	// (dead owner) within the next tick.
	migratingWatchdogIntervalSeconds int

	// deadNodeReconcilerStalenessSeconds is the heartbeat-age
	// threshold beyond which a RUNNING instance on a (now-dead)
	// node is eligible for the failed-transition self-heal.
	// Default api.DeadNodeReconcilerStalenessSeconds = 120 s;
	// overridable via FAAS_DEAD_NODE_RECONCILER_STALENESS_SECONDS
	// -> WithDeadNodeReconcilerStalenessSeconds. Read inside
	// ReconcileDeadNodeInstances at tick time so the threshold is
	// always fresh — an operator tweak to the env var doesn't
	// require a schedd restart (the next tick picks it up).
	deadNodeReconcilerStalenessSeconds int
	// takeoverGuard, when set, must agree before the dead-node sweep fails a
	// node's instances (ADR-1344 §4, phase 2).
	takeoverGuard TakeoverGuard
	// deadNodeSettle holds the dead-node sweep back after this schedd saw
	// the store unavailable, until it has read the store without
	// interruption for the staleness window, so a store outage cannot fail
	// every running instance at once (ADR-1344 §5 rule 4).
	deadNodeSettle storeSettle
	// recoveryArbiter (Workstream B / issue #1184 / ADR-137) is the
	// single per-tick decision policy the migrator + deadnode
	// reconciler consult before any per-instance work. Task #61
	// folds both paths through it so the migrate-vs-recreate
	// verdict lives in one place (recovery_arbiter.go). nil is
	// tolerated — MigrateLiveInstances and ReconcileDeadNodeInstances
	// fall back to their legacy in-method decisions when the
	// arbiter isn't wired (unit-test fixtures; bootstrap window).
	recoveryArbiter *Arbiter
	// lostVMs holds the VMs RecreateInstance parked while their node looked
	// dead; DestroyLostVMs reclaims them when the node answers (H9-171).
	lostVMs lostVMSet
	// pressureAggregator (Tier A9 / ADR-087) is the in-process
	// sliding-window per-app counter of WakeResult{AtCapacity: true}
	// returns. The engine increments it at every AtCapacity return
	// site; the pressure-rebalancer (pkg/sched/pressure_rebalancer.go)
	// polls it every PressureReassessmentIntervalSeconds. Nil is
	// tolerated by IncAtCapacity (test fixtures without the
	// aggregator stay buildable).
	pressureAggregator *PressureAggregator
	// pressureThresholdPerMin mirrors api.PressureAtCapacityThresholdPerMin.
	// Per-app event count over a 60s sliding window that marks the
	// app as "pressured". Default 5; overridable via
	// FAAS_PRESSURE_THRESHOLD_PER_MIN -> WithPressureConfig.
	pressureThresholdPerMin int
	// pressureReassessmentIntervalSeconds mirrors
	// api.PressureReassessmentIntervalSeconds. Pressure-rebalancer
	// sweep cadence. Default 30; overridable via
	// FAAS_PRESSURE_REASSESSMENT_SECONDS -> WithPressureConfig.
	pressureReassessmentIntervalSeconds int
	// pressureMigrationPolicy mirrors api.PressureMigrationPolicy.
	// Closed-set string ∈ {skip_live, migrate_after_1, migrate_after_2}.
	// Parsed once at schedd startup; propagated via
	// WithPressureMigrationPolicy. Unknown values panic at startup.
	pressureMigrationPolicy string
	// pressureSweepCounter counts the consecutive sweeps the
	// pressure-rebalancer has launched for an app within the
	// current cooldown window. Reset on a successful reassign and
	// on the per-event Reset() call. The policy gate reads this
	// counter (migrate_after_2 opens the live-migration window on
	// the second sweep).
	pressureSweepCounter map[string]int
	// pressureSweepMu guards pressureSweepCounter. The map is
	// accessed by the engine (rebalance + reset) and the watcher
	// (increment before delegation); a single mutex keeps the
	// reads race-free without burning atomic shims.
	pressureSweepMu sync.Mutex

	brokerLag BrokerLagReader

	mu    sync.Mutex
	appMu map[string]*appLock // app_id -> serialisation lock, while held or awaited
	// primeBoots holds the instance IDs of snapshot primes booting without
	// the app lock (deploy-path review P12), so a customer park leaves them
	// to finish and park themselves.
	primeBoots sync.Map
	// snapshotGrace tracks, per deployment and node, when wakes started
	// cold-booting for want of a usable snapshot (wake_snapshot_grace.go).
	snapshotGrace snapshotGraceTracker
	// frozenTier (ADR-1151, schedd `frozen_tier`) freezes idle eligible
	// instances in place instead of parking them. Thaw and frozen parks run
	// either way.
	frozenTier atomic.Bool
	// probeHostAppsSuffix (ADR-20261119140000) is the leading-dot apps
	// domain readiness probes name as Host; nil keeps the legacy probe.
	probeHostAppsSuffix atomic.Pointer[string]
	// frozenFastPath (ADR-1740, schedd `frozen_fast_path`) thaws a frozen
	// VM from the ticket recorded when it froze; thawTickets holds them.
	frozenFastPath atomic.Bool
	thawTickets    frozenTickets
	// devPrimeServes (ADR-20261122200000, runtime config
	// dev_prime_serves_enabled) lets a `gregale dev` deployment go live from
	// its healthy prime instead of capturing, publishing and parking it.
	devPrimeServes atomic.Bool
	// leavingNodes holds the IDs of nodes that no longer admit work
	// (draining, maintenance, ...), from the recovery runner's node list
	// (ADR-20261024085817). Thaw, warm-pool resume and freeze consult it
	// so a draining node does not take resident work back.
	leavingNodes atomic.Pointer[map[string]struct{}]
	// admittingCeilings holds each admitting, active node's RAM admission
	// ceiling from the same node list, so the floor's headroom counts nodes
	// this ledger holds nothing on (ADR 20261031190030, floor_headroom.go).
	admittingCeilings atomic.Pointer[map[string]int]
	// drainRequestBound bounds how long a drain park waits for a withdrawn
	// instance's in-flight requests; zero is
	// api.ServiceReplicaDrainTimeoutSeconds.
	drainRequestBound time.Duration
	// ownerCacheEnabled (ADR-1741, schedd `owner_cache`) serves production
	// admissions from owners, the per-app owner cache.
	ownerCacheEnabled atomic.Bool
	owners            ownerCache
	// frozenTierApps (schedd `frozen_tier_apps`) extends the frozen tier
	// from functions to request-mode apps.
	frozenTierApps atomic.Bool
	// frozenTierWorkers (schedd `frozen_tier_workers`) lets a worker pool
	// freeze its surplus workers and thaw them before booting new ones
	// (ADR-20261019103000).
	frozenTierWorkers atomic.Bool
	// earlyFreezeAfterMS (schedd `frozen_tier_early_freeze_after_s`,
	// ADR-20261021215353) freezes quiet between_requests instances this long
	// after their last request instead of at their idle timeout; 0 is off.
	earlyFreezeAfterMS atomic.Int64
	// restorePlacementMu serializes only the brief choose-and-reserve window
	// for snapshot restores. restorePlacementInFlight approximates vmmd's
	// per-node restore I/O pressure until each CreateFromSnapshot RPC returns;
	// restorePlacementLeases holds this engine's shared lease IDs, which the
	// shared count leaves out because restorePlacementInFlight has them.
	restorePlacementMu       sync.Mutex
	restorePlacementInFlight map[string]int
	restorePlacementLeases   map[string]struct{}
	// restartMu/restartInFlight coalesce duplicate restart notifications for
	// one app. The notification is a best-effort hint and can be delivered
	// more than once, so a second caller waits for the first park+fresh-wake
	// operation and receives the same outcome.
	restartMu        sync.Mutex
	restartInFlight  map[string]*restartCall
	restartCompleted map[string]completedRestart
	restartPrunedAt  time.Time
	// serviceAppMu serialises service replica allocation and worker singleton
	// convergence across all live deployments for an app. It is distinct from
	// appMu because lifecycle reconciliation invokes admission, which acquires
	// appMu itself, and from serviceMu, which protects one deployment's state
	// transition.
	serviceAppMu keyedLocks
	// serviceMu serialises replica reconciliation per deployment. It is
	// separate from appMu because reconciliation invokes admission, which
	// must acquire appMu itself.
	serviceMu keyedLocks
	// wakeCoord coordinates demand within one selected deployment (ADR-098/375).
	// Lazily initialised in NewEngine. Lock discipline is a LEAF:
	// wakeCoord.mu is taken and released BEFORE e.lockApp(appID).
	wakeCoord *wakeCoord

	// warmAffinity is the sticky-warm cache (placement scheduler PR,
	// ADR-025). Defaults to a zero-TTL cache that always returns "no
	// hint" so pre-PR test fixtures keep their existing behaviour.
	// Production wires a real cache via WithWarmAffinity (cmd/schedd/
	// main.go). nil is tolerated by RecordWake / LastWarmNode so a
	// missed wiring is a silent no-op rather than a nil-deref panic.
	warmAffinity *WarmAffinity

	// upstreamAffinity (ADR-098 PR-D) is the connection-aware
	// placement bias. Defaults to nil (FAAS_UPSTREAM_AFFINITY=0
	// branch) so pre-PR test fixtures keep their existing
	// behaviour. Production wires a real cache via
	// WithUpstreamAffinity. nil is tolerated by Score (returns
	// ok=false → chooser falls back to legacy tie-break) so a
	// missed wiring is a silent no-op rather than a nil-deref
	// panic — parallel to warmAffinity's contract above.
	upstreamAffinityMu sync.RWMutex
	upstreamAffinity   *UpstreamAffinity

	// overage is the spend-cap pause-workload seam (issue #561).
	// Nil tolerates the gate branch as a no-op (pre-#561 fixtures
	// keep their existing behaviour); production cmd/schedd wires
	// `newMemCacheOverageChecker(store, 5*time.Second)` via
	// WithOverageChecker. The branch fires inside admitGate AFTER
	// the existing min-floor check — a cap-reached app should not
	// even be considered for warm-hint recycling (issue #462's
	// min-floor is a wake-shape concern, the cap is a budget
	// concern, separated in time so the audit row is unambiguous).
	overage OverageChecker
	// capSubjects remembers, per organization, whether it is its apps'
	// billing subject, so the spend cap gate reads the right cap without a
	// store read per wake (ADR-20261030093512).
	capSubjects spendCapSubjects
	// planFits remembers, per billing subject, which of its apps are
	// outside its plan, so wakes refuse them without a store read per wake
	// (ADR-20261103131742).
	planFits planFitCache
	// (obs, cap) cents ride on the (outcome, obs, cap) tuple
	// admitGate returns. The earlier field-on-Engine shape was
	// racy across goroutines hitting the cap-reached branch.
	// See admitGate's doc for the full rationale.

	// warmBroadcaster is the push-side of sticky-warm affinity
	// (ADR-025 axis 4). Every RecordWake that actually changes the
	// (appID → nodeID) entry fans out a WarmHintEvent to every
	// subscribed consumer (today: every gatewayd-internal's StreamWarmHints
	// gRPC stream). nil is tolerated by admitAndDispatch (the emit
	// call becomes a no-op) so pre-PR test fixtures that don't wire
	// the broadcaster keep their existing single-box behaviour.
	//
	// Initialised eagerly inside NewEngine (not lazily via
	// WithWarmBroadcaster) because the only producer is the engine
	// itself, and a nil broadcaster at emit time would mask a missed
	// wiring as a silent no-op — eager init catches that mistake at
	// daemon startup.
	warmBroadcaster *warmHintBroadcaster

	// capacityTable is the vmmd→schedd live-capacity cache
	// (ADR-025 axis 5). The handler in pkg/scheddgrpc drives
	// table.Replace on every ReportCapacity RPC event; the
	// chooser (engine.go::applyLiveCapacityMB, PR-2) reads via
	// Lookup before falling back to store.ComputeNodeUsedMB.
	//
	// Initialised eagerly inside NewEngine (not lazily via
	// WithCapacityTable) because the only writer is the gRPC
	// handler and a nil table at lookup time would silently
	// degrade to stale-store — eager init catches a missed
	// wiring at daemon startup.
	//
	// nil is tolerated by the chooser (Lookup returns false)
	// and by the handler (the SchedAPI seam surfaces a nil-safe
	// accessor) so pre-axis-5 test fixtures that don't wire a
	// table keep their existing single-box behaviour.
	capacityTable *nodeCapacityTable

	// nodeRegistry is the notification-backed active-node snapshot used by
	// placement and fleet observers. It is seeded at startup and updated by
	// compute_node_changed; nil keeps older unit fixtures on the store path.
	nodeRegistry *NodeRegistry
	// restartNotices are the nodes whose vmmd is restarting under a planned
	// notice (vmmd restart adoption ADR §3); placement tries others first.
	restartNotices *RestartNotices
	// breaker counts platform-attributable wake failures per node and opens
	// the node's durable wake breaker (ADR-20261022184531 step 3).
	breaker *nodeWakeBreaker
	// nodeBoots is this scheduler's per-node boot breaker and streams its
	// view of the capacity streams it receives (ADR-20261029085904).
	nodeBoots *nodeBootBreaker
	streams   *capacityStreamWatch
	// cpuPressureReadings and cpuPressureHolds, when set, make this schedd
	// hold the nodes whose readings it receives under CPU pressure
	// (ADR 20261030100950, node_cpu_pressure.go).
	cpuPressureReadings CPUPressureReadings
	cpuPressureHolds    *cpuPressureHolds
	// frozenProactiveCompress, compressBackoff and frozenCompressOne drive
	// proactive compression of frozen VMs (ADR 20261031143521,
	// frozen_proactive_compress.go); frozenCompressOne replaces the vmmd
	// call in tests.
	frozenProactiveCompress bool
	compressBackoff         *frozenCompressBackoff
	frozenCompressOne       func(ctx context.Context, instanceID string) string
	// frozenYieldOne replaces parking a frozen VM for admission in tests
	// (ADR 20261031190030, frozen_yield.go); it reports whether it parked.
	frozenYieldOne func(ctx context.Context, instanceID, reason string) bool
	// nodeMemoryLocal measures this scheduler's node for its peers, and
	// nodeMemoryReports caches every node's report (ADR 20261101091815,
	// node_memory_reports.go). nodeVMChargeLocal adds each VM's charge to
	// the report (ADR-20261205174347 §4 amendment 1).
	nodeMemoryLocal   NodeMemorySource
	nodeVMChargeLocal NodeVMChargeSource
	nodeMemoryReports atomic.Pointer[map[string]state.NodeMemoryReport]

	// telemetryCache is the receiver for the batched vmmd Stats rows carried
	// on the persistent ReportCapacity stream. The instance-stats poller
	// projects it locally instead of dialing every compute node.
	telemetryCache *NodeTelemetryCache
	// nodePresence tracks complete vmmd instance sets so a healthy node
	// restart cannot leave RUNNING database rows for VMs that no longer
	// exist locally.
	nodePresence *nodePresenceTracker

	// usageCache is the short TTL cache for the bulk store fallback used when
	// a node has no fresh vmmd capacity report.
	usageCache *NodeUsageCache
	// cpuUsageCache and vcpuUsageCache bound placement's booked CPU and vCPU
	// reads the same way. Each wake ran both aggregates over the candidate
	// nodes' live instances (ADR 20261104143005); the local ledger's own
	// bookings are still read fresh and win when higher.
	cpuUsageCache  *NodeUsageCache
	vcpuUsageCache *NodeUsageCache

	// now is the clock source for the chooser's freshness check
	// (applyLiveCapacityMB). Defaults to time.Now inside NewEngine.
	// Tests override via `Engine.now = func() time.Time { return ... }`
	// to fast-forward the CapacityFreshness budget without sleeping.
	now func() time.Time

	// pressurePark is the reaper's latest list of idle instances a wake
	// refused for fleet capacity may park (ADR-643).
	pressurePark pressureParkView

	// egressAbuseRecycles is each account's recent abuse recycle times, used
	// for the account abuse hold escalation only when the store cannot
	// record strikes (test fakes). Production stores keep the strikes in
	// account_abuse_strikes (ADR-20261113133500).
	egressAbuseMu       sync.Mutex
	egressAbuseRecycles map[string][]time.Time

	// workerScaleIn holds each worker pool's recent demand recommendations
	// for the scale-in stabilization window. It is per schedd and in
	// memory: a restart forgets it, and the pool then holds its size for
	// one window before shrinking.
	workerScaleIn *workerScaleInStabilizer
	// workerStops tracks worker stops the pool reconciler runs in the
	// background (see worker_stop.go).
	workerStops *workerStopTracker

	// nodeKeys is the in-memory (key_id → *ecdsa.PublicKey)
	// registry the ReportCapacity handler consults to verify
	// the report's node_signature (ADR-053). Populated by the
	// 'compute_node_changed' pg_notify listener at startup;
	// refreshed on every node key INSERT/UPDATE/DELETE.
	//
	// nil means "signature verification disabled" — pre-slice-3
	// schedd accepts every report as in axis 5. Slice-3 schedd
	// always returns a non-nil registry; the production wiring
	// sets it inside cmd/schedd/main.go's NewEngine caller via
	// WithNodeKeyRegistry (or any future wiring seam).
	nodeKeys *NodeKeyRegistry

	// defaultLocalNodeID is the resolved UUID of the 'default-local'
	// compute_node (issue #97 / ADR-025 axis 3). Looked up once at
	// construction via ComputeNodeByName so the router can resolve
	// target URLs without re-asking the store on every wake. The
	// Router also gets the full active set at startup, but the engine
	// keeps a separate copy because (a) Park / KillStuck need the
	// default-local id without a Store round-trip on the destroy
	// path, and (b) test fixtures that construct the engine without
	// a router still have a usable default-local UUID for cold-boot
	// single-box paths.
	defaultLocalNodeID string

	// bootBudget overrides the §6.1 vmmd call budget. It is nil in every
	// production path — NewEngine never sets it and there is no exported
	// setter — so budgetFor falls through to the bootTimeout constants.
	// The §6.1 budgets remain spec, not operator preference (see the
	// const block above); this field is a *test* seam, not a config knob.
	//
	// Why it exists: the two deadline-enforcement tests used to prove the
	// budget by sleeping a fake vmmd past a real 35s ColdBootTimeout and
	// waiting. That was 70s of the package's 74.5s and made pkg/sched the
	// critical path of the whole `go test ./...` run. Injecting a 200ms
	// budget proves the same property — reservation released, row FAILED,
	// context.DeadlineExceeded surfaced — in 0.2s, and the spec numbers
	// themselves are pinned directly by TestBootTimeout_SpecBudgets.
	bootBudget func(state.State) time.Duration

	// Worker event callbacks share the bounded recovery pool with sweeps.
	workerReconcileSubmit func(context.Context, string)
}

// budgetFor returns the vmmd call budget for a row in state s: the
// injected test budget when one is set, otherwise the §6.1 constants.
func (e *Engine) budgetFor(s state.State) time.Duration {
	if e.bootBudget != nil {
		return e.bootBudget(s)
	}
	return bootTimeout(s)
}

// budgetForWake returns the deadline for the full vmmd operation. A snapshot
// wake is allowed the cold-boot budget because vmmd may need to fall back to a
// cold boot after a restore miss or a slow snapshot load. Reusing the 6-second
// WAKING context for that fallback cancels the cold boot before it can start.
// The test override remains authoritative so deadline tests stay fast.
func (e *Engine) budgetForWake(in bootInput) time.Duration {
	if e.bootBudget != nil {
		return e.bootBudget(in.initState)
	}
	// A cold boot, or a restore that may fall back to one, gets the app's
	// startup window (ADR-20261114120000).
	extension := primeStartupExtension(in.spec.StartupDeadlineS)
	if in.haveSnap && in.snapKey != "" {
		return ColdBootTimeout + extension
	}
	if in.initState == state.StateColdBooting {
		return e.budgetFor(in.initState) + extension
	}
	return e.budgetFor(in.initState)
}

// ownsApp reports whether this scheduler may mutate an app's runtime state.
// A node-local scheduler owns exactly its apps.node_id shard. An owner-less
// scheduler is the legacy single-box/default-local scheduler; it must not also
// act on apps assigned to a real compute node, otherwise the central and
// node-local schedulers race the same park and each keeps an independent
// admission ledger.
// Every call is counted (ADR-062 amplification): pg_notify carries no
// routing, so an app-scoped notification reaches every schedd in the fleet
// and all but one discard it right here. Counting the discards is what turns
// "broadcast is wasteful in principle" into a number that can justify — or
// not justify — per-owner channels.
func (e *Engine) ownsApp(app state.App) bool {
	owned := e.ownsAppDecision(app)
	if e.ops != nil {
		e.ops.ObserveAppOwnership(owned)
	}
	return owned
}

// OwnsApp is ownsApp for the background triggers (floor, scale-up,
// targets) that enumerate apps themselves. It does not count toward the
// notification-discard metric ownsApp feeds.
func (e *Engine) OwnsApp(app state.App) bool {
	return e.ownsAppDecision(app)
}

// ownsInstanceApp reports whether this scheduler owns the app of an instance
// row, as wakes decide. An instance with no app, or whose app cannot be read,
// counts as owned, as the stuck-row watchdog swept every row before
// ADR-20261028200212.
func (e *Engine) ownsInstanceApp(ctx context.Context, appID string) bool {
	if appID == "" || e.ownerNodeID == "" && e.defaultLocalNodeID == "" {
		return true
	}
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return true
	}
	return e.ownsAppDecision(app)
}

// ClaimNodeID is the node whose apps this scheduler owns besides apps with
// no node, or "" when it owns every app. The durable replay worker claims only
// the wakes and restarts of these apps.
func (e *Engine) ClaimNodeID() string { return e.claimNodeID() }

// claimNodeID is the node whose apps ownsAppDecision accepts besides apps
// with no node, or "" when this engine owns every app.
func (e *Engine) claimNodeID() string {
	if e.ownerNodeID != "" {
		return e.ownerNodeID
	}
	return e.defaultLocalNodeID
}

func (e *Engine) ownsAppDecision(app state.App) bool {
	if app.NodeID == "" {
		return true
	}
	if e.ownerNodeID != "" {
		return app.NodeID == e.ownerNodeID
	}
	if e.defaultLocalNodeID != "" {
		return app.NodeID == e.defaultLocalNodeID
	}
	return true
}

// NewEngine wires the engine. notif may be nil (notifications are best-effort in
// tests); log may be nil (slog default); ops may be nil (tests don't assert on
// metrics).
//
// The ctx parameter scopes the constructor's ComputeNodeByName
// bootstrap read (issue #97 / ADR-025 axis 3). Production callers
// pass the daemon's lifecycle ctx; tests pass context.Background()
// wrapped with a t.Deadline-derived timeout if they want a fast
// failure on a missing seed. A lookup failure is a hard error:
// schedd cannot admit wakes without a valid default-local node_id,
// so the daemon refuses to start. The caller (cmd/schedd/main.go)
// logs and exits non-zero; this avoids the silent-degradation
// failure mode where NewEngine returned an Engine with an empty
// defaultLocalNodeID and the next CreateInstance failed at the FK
// with a cryptic "null value in column "node_id"" error far away
// from the root cause (missing migration 00024).
func NewEngine(ctx context.Context, store state.Store, ledger *NodeLedger, vmm RoutedVMM, notif Notifier, fcVer string, log *slog.Logger) (*Engine, error) {
	if log == nil {
		log = slog.Default()
	}
	e := &Engine{
		restartNotices:           NewRestartNotices(store),
		store:                    store,
		ledger:                   ledger,
		vmm:                      vmm,
		notif:                    notif,
		fcVer:                    fcVer,
		log:                      log,
		jobContext:               ctx,
		appMu:                    map[string]*appLock{},
		restorePlacementInFlight: map[string]int{},
		restartInFlight:          map[string]*restartCall{},
		restartCompleted:         map[string]completedRestart{},
		wakeCoord:                newWakeCoord(),
		breaker:                  newNodeWakeBreaker(),
		warmBroadcaster:          newWarmHintBroadcaster(),
		capacityTable:            newNodeCapacityTable(),
		nodeBoots:                newNodeBootBreaker(),
		streams:                  newCapacityStreamWatch(),
		telemetryCache:           NewNodeTelemetryCache(),
		nodePresence:             newNodePresenceTracker(),
		usageCache:               NewNodeUsageCache(),
		cpuUsageCache:            NewNodeUsageCache(),
		vcpuUsageCache:           NewNodeUsageCache(),
		workerScaleIn:            newWorkerScaleInStabilizer(time.Duration(api.WorkerScaleInStabilizationSeconds) * time.Second),
		workerStops:              newWorkerStopTracker(),
		now:                      time.Now, // tests override post-construction
	}
	e.initCIJobsRuntime()
	// Resolve default-local. Use a bounded context so a wedged DB
	// doesn't block the daemon's boot forever — the watchdog goroutine
	// in cmd/schedd/main.go is the right place for retry, not here.
	bootCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	node, err := store.ComputeNodeByName(bootCtx, state.DefaultLocalNodeName)
	if err != nil {
		return nil, fmt.Errorf("sched: resolve default-local compute_node %q: %w", state.DefaultLocalNodeName, err)
	}
	if node.ID == "" {
		return nil, fmt.Errorf("sched: default-local compute_node %q has empty id", state.DefaultLocalNodeName)
	}
	e.defaultLocalNodeID = node.ID
	if leaseStore, ok := store.(state.HostPortLeaseStore); ok {
		if err := leaseStore.ReconcileHostPortLeases(bootCtx); err != nil {
			return nil, fmt.Errorf("sched: reconcile container host-port leases: %w", err)
		}
	}
	return e, nil
}

// SetBrokerLagReader attaches a broker lag reader for worker queue autoscaling.
func (e *Engine) SetBrokerLagReader(r BrokerLagReader) {
	if e != nil {
		e.brokerLag = r
	}
}

// WithBrokerLagReader attaches a broker lag reader for builder-style wiring.
func (e *Engine) WithBrokerLagReader(r BrokerLagReader) *Engine {
	e.SetBrokerLagReader(r)
	return e
}

// WithOpsMetrics attaches a metrics bag to the engine for the §6.1
// watchdog's per-(from,to) kill counter and the audit-log write-failure
// counter. Returns the engine for builder-style wiring.
func (e *Engine) WithOpsMetrics(ops *wire.OpsMetrics) *Engine {
	e.ops = ops
	return e
}

// WithWorkerScaleInStabilization replaces the worker-pool scale-in window.
// Zero or negative disables stabilization so computed demand shrinks a pool
// on the tick that observes it.
func (e *Engine) WithWorkerScaleInStabilization(window time.Duration) *Engine {
	e.workerScaleIn = newWorkerScaleInStabilizer(window)
	return e
}

func (e *Engine) WithJobFlexibleMetrics(metrics *wire.JobFlexibleMetrics) *Engine {
	e.jobFlexibleMetrics = metrics
	return e
}

func (e *Engine) WithJobDispatchMetrics(metrics *wire.JobDispatchMetrics) *Engine {
	e.jobDispatchMetrics = metrics
	return e
}

// WithWarmAffinity attaches the sticky-warm cache (placement scheduler
// PR, ADR-025). The engine reads LastWarmNode for the request hint
// before calling ChoosePlacement and records the chosen node on a
// successful admit. nil is tolerated (records become no-ops, hints
// always empty) so legacy test fixtures that don't wire this keep
// their existing single-box behaviour.
func (e *Engine) WithWarmAffinity(w *WarmAffinity) *Engine {
	e.warmAffinity = w
	return e
}

// WithUpstreamAffinity attaches the connection-aware placement
// bias (ADR-098 PR-D). The engine reads Score(appID) before
// calling ChoosePlacement and stamps Request.PreferredRegion;
// the chooser honors it via the upstream_fit tie-break in
// betterCandidate. nil is tolerated (Score returns ok=false →
// legacy tie-break) so legacy test fixtures that don't wire
// this keep their existing single-box behaviour.
func (e *Engine) WithUpstreamAffinity(u *UpstreamAffinity) *Engine {
	e.upstreamAffinityMu.Lock()
	e.upstreamAffinity = u
	e.upstreamAffinityMu.Unlock()
	return e
}

// UpstreamAffinity returns the currently configured placement cache. It is a
// snapshot accessor for the runtime-config watcher; nil means the chooser
// should fail open to its legacy placement order.
func (e *Engine) UpstreamAffinity() *UpstreamAffinity {
	if e == nil {
		return nil
	}
	e.upstreamAffinityMu.RLock()
	u := e.upstreamAffinity
	e.upstreamAffinityMu.RUnlock()
	return u
}

// WithOverageChecker attaches the spend-cap pause-workload seam
// (issue #561). The engine consults the checker inside admitGate
// AFTER the existing min-floor branch; a cap-reached app refuses new
// wakes with `*api.Problem{Code: CodeAdmissionRefused}`. nil is
// tolerated (the branch becomes a no-op, all wakes proceed normally)
// so legacy fixtures that don't wire the seam keep their existing
// behaviour. Production cmd/schedd wires
// `newMemCacheOverageChecker(store, 5*time.Second)`.
func (e *Engine) WithOverageChecker(c OverageChecker) *Engine {
	e.overage = c
	return e
}

// WithVerifier attaches the build-attestation verifier. Production
// wiring is in cmd/schedd/main.go (which fails to start on a
// nil / missing pub-key path). Tests that never reach the wake
// site (scheduler-load + watchdog tests) leave this nil — the
// verify call is gated on `e.verifier != nil` so the absence is
// benign for the unit-test surface.
func (e *Engine) WithVerifier(v LayerVerifier) *Engine {
	e.verifier = v
	return e
}

// WithAudit attaches the IAM-4 audit seam for the cold-boot
// characterization path (ADR-051 PR-D review finding #6).
// Distinct from pkg/sched/loop.go::Loop.WithAudit, which serves
// the cron-fired path; this setter scopes audit emission to the
// wake path. nil opts out (no row written) so pre-PR-D fixtures
// keep their existing behaviour. Production cmd/schedd wires the
// same `audit.New(store, log, ops, "schedd")` instance Loop uses.
func (e *Engine) WithAudit(a *audit.Auditor) *Engine {
	e.audit = a
	return e
}

// WithEvents stamps the wake-timeline fan-out (issue #517 / PR-C,
// ADR-064) on the engine. Sibling of WithAudit — pkg/events.
// Platform drives the canonical wake.* event vocabulary
// (queue_accepted, admitted, boot_started, boot_completed,
// boot_failed, park_started, park_completed, stalled) from the
// schedd wake path. nil opts out (no row written) so pre-PR-C
// fixtures keep their existing behaviour. Production cmd/schedd
// wires the same `events.NewPlatform("schedd", store, log, ops,
// broadcaster)` instance cmd/main.go uses.
func (e *Engine) WithEvents(p *events.Platform) *Engine {
	if e == nil {
		return e
	}
	e.events = p
	return e
}

// WithOwnerNodeID stamps the Phase 2 / Gate A owner shard key
// on the engine. cmd/schedd wires the same id it passes to
// scheddgrpc.WithOwner; choosePlacementLocked pins
// placement.NodeID = ownerNodeID when set, refuses to admit
// an app whose apps.node_id != owner. Empty = legacy
// single-box posture: the chooser picks freely across active
// nodes. Safe to call concurrently with the wake path: reads
// of e.ownerNodeID race only with the initial stamp.
// WithRebalanceConfig overrides the Tier A4 (ADR-064)
// rebalancer tunables for this Engine. Production defaults
// are api.RebalanceCooldownSeconds=60 and
// api.RebalanceMaxPerTickPerNode=50; schedd main reads
// FAAS_REBALANCE_COOLDOWN_SECONDS + FAAS_REBALANCE_MAX_PER_TICK
// once at startup and threads them through here so the envs
// take effect without restarting the engine. Panics on
// non-positive inputs (a bad env must NOT silently default
// back to the api.* constants — that'd mask operator typos).
func (e *Engine) WithRebalanceConfig(cooldownSeconds, maxPerTick int) *Engine {
	if cooldownSeconds <= 0 {
		panic(fmt.Sprintf("sched: WithRebalanceConfig: cooldownSeconds must be > 0, got %d", cooldownSeconds))
	}
	if maxPerTick <= 0 {
		panic(fmt.Sprintf("sched: WithRebalanceConfig: maxPerTick must be > 0, got %d", maxPerTick))
	}
	e.rebalanceCooldownSeconds = cooldownSeconds
	e.rebalanceMaxPerTick = maxPerTick
	return e
}

// WithMigrateLiveConfig (Tier A5 / ADR-066) sets the per-engine
// override for the live-instance migration per-tick cap. Same
// "panic on bad env" contract as WithRebalanceConfig: a typo in
// FAAS_MIGRATE_LIVE_MAX_PER_TICK must not silently fall back to
// the api.* default.
func (e *Engine) WithMigrateLiveConfig(maxPerTick int) *Engine {
	if maxPerTick <= 0 {
		panic(fmt.Sprintf("sched: WithMigrateLiveConfig: maxPerTick must be > 0, got %d", maxPerTick))
	}
	e.migrateLiveMaxPerTick = maxPerTick
	return e
}

// WithMigrateLiveLeaseSeconds (Tier A5 / ADR-066) sets the
// per-engine override for the live-instance migration lease
// window (the upper bound on the four-phase handoff). Same
// "panic on bad env" contract as WithMigrateLiveConfig: a typo
// in FAAS_MIGRATE_LIVE_LEASE_SECONDS must not silently fall
// back to the api.* default.
func (e *Engine) WithMigrateLiveLeaseSeconds(seconds int) *Engine {
	if seconds <= 0 {
		panic(fmt.Sprintf("sched: WithMigrateLiveLeaseSeconds: seconds must be > 0, got %d", seconds))
	}
	e.migrateLiveLeaseSeconds = seconds
	return e
}

// WithMigratingWatchdogTickLimit (Tier A6 / ADR-067) sets the
// per-tick cap on the migration-reconcile loop. Same
// "panic on bad env" contract as WithMigrateLiveLeaseSeconds: a
// typo in FAAS_MIGRATING_WATCHDOG_TICK_LIMIT must not silently
// fall back to the api.* default.
func (e *Engine) WithMigratingWatchdogTickLimit(n int) *Engine {
	if n <= 0 {
		panic(fmt.Sprintf("sched: WithMigratingWatchdogTickLimit: n must be > 0, got %d", n))
	}
	e.migratingWatchdogTickLimit = n
	return e
}

// WithMigratingWatchdogIntervalSeconds (Tier A6 / ADR-067) sets
// the per-tick cadence on which the migration-reconcile loop
// runs. Same "panic on bad env" contract as the other With*
// setters.
func (e *Engine) WithMigratingWatchdogIntervalSeconds(seconds int) *Engine {
	if seconds <= 0 {
		panic(fmt.Sprintf("sched: WithMigratingWatchdogIntervalSeconds: seconds must be > 0, got %d", seconds))
	}
	e.migratingWatchdogIntervalSeconds = seconds
	return e
}

// WithWakeRateLimiter wires the per-app + per-account wake-admission
// rate-limit primitive (ADR-099 PR-0 / ADR-080 Risk #1). A nil value
// is allowed — the rate-limit check then short-circuits to "allow",
// preserving the pre-PR-0 behaviour for unit tests that don't exercise
// the throttle. Production cmd/schedd wires NewWakeRateLimiter() so a
// runaway dispatch fan-out (cron storm, jobs burst) cannot OOM the
// control plane on cold-boot.
//
// Pass the same *WakeRateLimiter to WithRateLimiterForgetting on
// account / app delete events so the buckets don't leak. (Not wired
// in PR-0 — the apid-side Forget hook lands with the delete handlers
// in PR-D; the in-memory bucket leak is bounded by the per-process
// lifetime and surfaced via WakeRateLimiter.BucketCount() in /metrics.)
func (e *Engine) WithWakeRateLimiter(l *WakeRateLimiter) *Engine {
	e.wakeLimiter = l
	return e
}

// WithDeadNodeReconcilerStalenessSeconds sets the heartbeat-age
// threshold beyond which a RUNNING instance on a dead node is
// eligible for the failed-transition self-heal. Same "panic on
// bad env" contract as the other With* setters: a typo in
// FAAS_DEAD_NODE_RECONCILER_STALENESS_SECONDS must not silently
// fall back to the api.* default. The value is read at every
// tick, so an operator can lower it mid-flight if a customer
// complains about a billing interval they consider too long.
// WithTakeoverGuard makes the dead-node sweep consult guard before it fails
// a stale-looking node's instances (ADR-1344 §4, phase 2).
func (e *Engine) WithTakeoverGuard(guard TakeoverGuard) *Engine {
	e.takeoverGuard = guard
	return e
}

func (e *Engine) WithDeadNodeReconcilerStalenessSeconds(seconds int) *Engine {
	if seconds <= 0 {
		panic(fmt.Sprintf("sched: WithDeadNodeReconcilerStalenessSeconds: seconds must be > 0, got %d", seconds))
	}
	e.deadNodeReconcilerStalenessSeconds = seconds
	return e
}

// WithStoreOutageAtStartup holds the dead-node sweep for a full staleness
// window of store access when this process saw the store unavailable before
// the engine existed (ADR-1344 §5 rule 4): it waited for the database at
// boot, or waited for its lease through store errors. Every heartbeat is
// then old because nobody could write one.
func (e *Engine) WithStoreOutageAtStartup(outage bool) *Engine {
	if outage {
		e.deadNodeSettle.hold()
	}
	return e
}

// WithPressureConfig (Tier A9 / ADR-087) sets the per-engine
// overrides for the capacity-pressure rebalancer tunables — the
// aggregation threshold and the reassessment sweep cadence.
// Same "panic on bad env" contract as WithRebalanceConfig: a
// typo in FAAS_PRESSURE_THRESHOLD_PER_MIN or
// FAAS_PRESSURE_REASSESSMENT_SECONDS must not silently fall back
// to the api.* defaults. The values are read at every sweep, so
// an operator tweak to the env vars doesn't require a schedd
// restart (the next tick picks them up).
func (e *Engine) WithPressureConfig(thresholdPerMin, reassessmentSeconds int) *Engine {
	if thresholdPerMin <= 0 {
		panic(fmt.Sprintf("sched: WithPressureConfig: thresholdPerMin must be > 0, got %d", thresholdPerMin))
	}
	if reassessmentSeconds <= 0 {
		panic(fmt.Sprintf("sched: WithPressureConfig: reassessmentSeconds must be > 0, got %d", reassessmentSeconds))
	}
	e.pressureThresholdPerMin = thresholdPerMin
	e.pressureReassessmentIntervalSeconds = reassessmentSeconds
	return e
}

// WithPressureMigrationPolicy (Tier A9 / ADR-087) sets the
// per-engine override for the pressure-rebalancer migration
// policy. Closed-set validation: a typo in
// FAAS_PRESSURE_MIGRATION_POLICY must not silently fall back to
// the api.* default. Unknown values panic at startup — closed-set
// is the contract; falling back to a default would mask operator
// typos that would silently change customer-facing latency.
func (e *Engine) WithPressureMigrationPolicy(policy string) *Engine {
	switch policy {
	case "skip_live", "migrate_after_1", "migrate_after_2":
		e.pressureMigrationPolicy = policy
	default:
		panic(fmt.Sprintf("sched: WithPressureMigrationPolicy: policy must be one of {skip_live, migrate_after_1, migrate_after_2}, got %q", policy))
	}
	return e
}

// WithPressureAggregator (Tier A9 / ADR-087) attaches the
// in-process sliding-window counter to the engine. The engine
// increments it at every WakeResult{AtCapacity: true} return;
// the watcher (pkg/sched/pressure_rebalancer.go) polls it for
// PressuredApps on each sweep. Nil is tolerated by the call
// sites (test fixtures without the aggregator stay buildable).
func (e *Engine) WithPressureAggregator(agg *PressureAggregator) *Engine {
	if e == nil {
		return e
	}
	e.pressureAggregator = agg
	if e.pressureSweepCounter == nil {
		e.pressureSweepCounter = make(map[string]int)
	}
	return e
}

// IncAtCapacity (Tier A9 / ADR-087) is the engine's hook into
// the pressure aggregator. Called at every WakeResult{AtCapacity:
// true} return site; the aggregator keeps a 60s sliding window
// per app. The Prom counter is incremented on the same path so
// the §12 dashboard panel stays consistent with the
// pressure-rebalancer trigger. Nil-safe on both aggregator and
// metrics so test fixtures without either keep building.
func (e *Engine) IncAtCapacity(appID, kind string) {
	if e == nil {
		return
	}
	if e.pressureAggregator != nil {
		e.pressureAggregator.IncAtCapacity(appID, time.Now())
	}
	if e.ops != nil {
		e.ops.AppAtCapacityTotal(appID, kind).Inc()
	}
}

// refuseExplicitDeployment records a refused wake of a named deployment. A
// refused deployment smoke is a failed verification, not load: it is logged
// with its reason, since the gateway can only answer 429, and it does not
// feed the pressure aggregator. Counting it as pressure made the rebalancer
// migrate an app between nodes while imaged kept retrying the smoke.
func (e *Engine) refuseExplicitDeployment(appID, deploymentID string, deploymentSmoke bool, reason, status string) {
	if !deploymentSmoke {
		e.IncAtCapacity(appID, "admit")
		return
	}
	if e.ops != nil {
		e.ops.AppAtCapacityTotal(appID, "admit").Inc()
	}
	e.log.Warn("sched: deployment smoke refused",
		"app", logsanitize.Field(appID), "deployment", deploymentID, "reason", reason, "status", status)
}

// IncrementPressureSweepCounter (Tier A9 / ADR-087) bumps the
// per-app consecutive-sweep counter the policy gate reads to
// open the live-migration window. Called by the watcher at
// every sweep before delegation; reset by the engine on a
// successful reassign.
func (e *Engine) IncrementPressureSweepCounter(appID string) int {
	if e == nil {
		return 0
	}
	e.pressureSweepMu.Lock()
	defer e.pressureSweepMu.Unlock()
	if e.pressureSweepCounter == nil {
		e.pressureSweepCounter = make(map[string]int)
	}
	e.pressureSweepCounter[appID]++
	return e.pressureSweepCounter[appID]
}

// ResetPressureSweepCounter (Tier A9 / ADR-087) clears the
// per-app consecutive-sweep counter after a successful reassign
// (or any other terminal event). The watcher also calls this
// between sweeps for apps that fell below the threshold.
func (e *Engine) ResetPressureSweepCounter(appID string) {
	if e == nil {
		return
	}
	e.pressureSweepMu.Lock()
	defer e.pressureSweepMu.Unlock()
	delete(e.pressureSweepCounter, appID)
}

func (e *Engine) WithOwnerNodeID(nodeID string) *Engine {
	if e == nil {
		return e
	}
	e.ownerNodeID = nodeID
	return e
}

// WithPublicAPIURL sets the public API URL workloads receive as
// GREGALE_API_URL (ADR-20261018101500 amendments 2026-10-31, 2026-12-04).
// Empty adds nothing.
func (e *Engine) WithPublicAPIURL(url string) *Engine {
	if e != nil {
		e.publicAPIURL = strings.TrimRight(strings.TrimSpace(url), "/")
	}
	return e
}

// WithWorkloadS3 sets the public S3 endpoint and region that apps holding a
// workload bucket grant receive as AWS_ENDPOINT_URL_S3 and AWS_REGION
// (ADR-20261122191423). Empty values fall back to the platform defaults.
func (e *Engine) WithWorkloadS3(endpoint, region string) *Engine {
	if e != nil {
		e.workloadS3Endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
		e.workloadS3Region = strings.TrimSpace(region)
	}
	return e
}

// withWorkloadS3Env completes an app's workload S3 credential setup: when
// the platform pointed AWS_CONTAINER_CREDENTIALS_FULL_URI at the guest's
// credential endpoint, an AWS SDK also needs the region and the S3 endpoint
// to work without code, so they are added unless the app sets either itself
// (api_env outranks manifest env in the guest, so the manifest is checked).
func (e *Engine) withWorkloadS3Env(app state.App, env []fcvm.APIEnvEntry) []fcvm.APIEnvEntry {
	if e == nil || app.Manifest.Env[api.WorkloadCredentialsEnv] != api.WorkloadObjectCredentialsEndpoint {
		return env
	}
	endpoint, region := e.workloadS3Endpoint, e.workloadS3Region
	if endpoint == "" {
		endpoint = api.DefaultObjectStoragePublicEndpoint
	}
	if region == "" {
		region = api.DefaultObjectStoragePublicRegion
	}
	set := func(key string) bool {
		if _, ok := app.Manifest.Env[key]; ok {
			return true
		}
		for _, entry := range env {
			if entry.Key == key {
				return true
			}
		}
		return false
	}
	if !set(api.WorkloadS3EndpointEnv) {
		env = append(env, fcvm.APIEnvEntry{Key: api.WorkloadS3EndpointEnv, Value: endpoint})
	}
	if !set("AWS_REGION") && !set("AWS_DEFAULT_REGION") {
		env = append(env, fcvm.APIEnvEntry{Key: "AWS_REGION", Value: region})
	}
	return env
}

// withPublicAPIURL adds GREGALE_API_URL to a workload's platform env unless
// the app sets it itself, as a variable (env) or in its manifest: api_env
// outranks manifest env in the guest, so the manifest is checked too. The
// manifest is the app's current one; schedd has no other, as for the S3 keys.
func (e *Engine) withPublicAPIURL(app state.App, env []fcvm.APIEnvEntry) []fcvm.APIEnvEntry {
	if e == nil || e.publicAPIURL == "" {
		return env
	}
	if _, ok := app.Manifest.Env[api.PublicAPIURLEnv]; ok {
		return env
	}
	for _, entry := range env {
		if entry.Key == api.PublicAPIURLEnv {
			return env
		}
	}
	return append(env, fcvm.APIEnvEntry{Key: api.PublicAPIURLEnv, Value: e.publicAPIURL})
}

// WithRecoveryArbiter wires the single per-tick decision policy
// (Workstream B / issue #1184 / ADR-137). Task #61 folds the
// live_migrator + deadnode_reconciler paths through the arbiter;
// before this setter lands they carried duplicate per-instance
// decision logic that raced. cmd/schedd constructs one Arbiter
// (sharing the dispatchers it wires — Engine itself satisfies
// the RecreateDispatcher interface) and passes it here. nil
// is tolerated for the unit tests that don't exercise the
// recovery flow (recovery_arbiter_test.go pins the
// nil-arbiter behaviour).
func (e *Engine) WithRecoveryArbiter(a *Arbiter) *Engine {
	if e == nil {
		return e
	}
	e.recoveryArbiter = a
	return e
}

// WithLivenessWindow attaches the per-deployment restart counter
// (issue #554 / ADR-078). DestroyForLivenessFailure calls
// RecordRestart on every destroy; on the Nth restart in the
// window the same call flips the parent app to evicted_cold and
// emits the instances.parked_liveness_exhausted audit row. nil
// is safe — the window check is skipped. Production cmd/schedd
// wires sched.NewLivenessWindow(window, maxN) at construction.

// createInstanceWithWakeRetry is the cluster-coord Layer 2 helper
// (multi-host safety cluster PR-5 / audit F4). Wraps
// store.CreateInstance; on a SQLSTATE 23505 (the partial unique
// index instances_wake_attempt_active_idx rejected the INSERT
// because another schedd already created an in-flight row with
// the same wake_id) it returns state.ErrWakeAlreadyInflight.
//
// The helper deliberately does NOT return the winner's row. The
// engine's downstream path (ledger.Admit, vmm.CreateColdBoot,
// SetInstanceRuntime, store.DeleteInstance, transitionWithKind,
// emitInstanceChanged) is keyed by (ins.ID, placement.NodeID) —
// if we returned the remote winner's row, this schedd would boot
// a LOCAL microVM tagged with a REMOTE instance UUID, double-
// billing the customer, double-allocating per-app concurrency
// slots, and (in single-box degenerate case) colliding on
// cgroup / jail uid / netns per spec §6.2-5. The partial unique
// index IS the cluster-coord primitive: one inserter wins, all
// others exit cleanly with a typed sentinel that the upstream
// surfaces through the existing error funnel.
//
// Retry policy: a single attempt. The partial unique index is
// binary (succeeds, or 23505) — once tripped, the winner's row
// is already in the table in WAKING / COLD_BOOTING; retries
// against the same wake_id always 23505 and never win. The
// jittered retry loop previously lifted into this helper was
// removed because (a) the binary guarantee above makes retries
// useless, and (b) the previous "winner-recovery" branch read
// the winner's row and returned it as if this schedd had minted
// it — that turned the helper into a dangerous lie (the layered
// downstream was never designed to be safe with a foreign row).
//
// Caller propagation: the three call sites (engine.go:1460 floor
// admit, :1764 wake dispatch, :3750 prime) wrap the sentinel
// with their own context and surface it as a typed error; the
// gateway-side retry / cron-side reschedule / redeploy handles
// the "another box handled it" follow-up. Callers that want to
// observe the winner's progress can call
// state.PgStore.ReadActiveInstanceForWakeID directly — the
// primitive remains exported for that purpose.
func (e *Engine) createInstanceWithWakeRetry(ctx context.Context, appID, deploymentID, initState string, ramMB int, nodeID, wakeID string) (state.Instance, error) {
	ins, err := e.store.CreateInstance(ctx, appID, deploymentID, initState, ramMB, nodeID, wakeID)
	if err == nil {
		return ins, nil
	}
	if errors.Is(err, state.ErrConcurrentWake) {
		// Loser path: another schedd (or this schedd's wakeCoord
		// released the slot to a peer race that landed just before
		// us) won the INSERT. Surfacing ErrWakeAlreadyInflight
		// unwinds the layered downstream — no ledger reservation,
		// no vmmd.CreateColdBoot, no row mutation — so the local
		// box cannot boot a microVM tagged with the remote winner's
		// instance UUID.
		return state.Instance{}, state.ErrWakeAlreadyInflight
	}
	// ADR-193: the durable per-node reservation refused. Surface the same
	// typed capacity Problem the ledger would have produced.
	return state.Instance{}, e.nodeCapacityProblem(err)
}

func hostPortRequestsForManifest(manifest state.AppManifest) []hostport.Request {
	if len(manifest.Ports) == 0 {
		return nil
	}
	requests := make([]hostport.Request, 0, len(manifest.Ports))
	for _, port := range manifest.Ports {
		requests = append(requests, hostport.Request{
			Name:      port.Name,
			Protocol:  hostport.Protocol(port.EffectiveProtocol()),
			GuestPort: port.Port,
		})
	}
	return requests
}

func (e *Engine) acquireHostPortLeases(ctx context.Context, nodeID, instanceID string, requests []hostport.Request) error {
	if len(requests) == 0 {
		return nil
	}
	store, ok := e.store.(state.HostPortLeaseStore)
	if !ok {
		return fmt.Errorf("sched: host-port lease store is not configured")
	}
	_, err := store.AcquireHostPortLeases(ctx, nodeID, instanceID, requests)
	return err
}

func (e *Engine) releaseHostPortLeases(ctx context.Context, nodeID, instanceID string) {
	if nodeID == "" || instanceID == "" {
		return
	}
	store, ok := e.store.(state.HostPortLeaseStore)
	if !ok {
		return
	}
	if err := store.ReleaseHostPortLeases(ctx, nodeID, instanceID); err != nil {
		e.log.Warn("sched: release host-port leases", "instance", instanceID, "node", nodeID, "err", err)
	}
}

func (e *Engine) WithLivenessWindow(w *LivenessWindow) *Engine {
	if e == nil {
		return e
	}
	e.livenessWindow = w
	return e
}

// WithTracer wires the OTel Tracer used for sched.wake +
// vmmd.create_* spans (issue #555 PR-3). When nil (the default), the
// engine emits no spans — the OTel SDK's noop fallback is a no-op
// cost. Production cmd/schedd wires the global tracer; legacy tests
// stay span-less.
func (e *Engine) WithTracer(tr oteltrace.Tracer) *Engine {
	if e == nil {
		return e
	}
	e.tracer = tr
	return e
}

// startCreateSpan begins a vmmd.create_* client span under the active
// wakeCtx (issue #555 PR-3). Returns the new child ctx and a nil-safe
// end func the caller MUST defer. extraAttrs is appended to the
// common app/instance/deployment triple; pass nil for the cold-boot
// path (no snap_id). When e.tracer is nil the helper is a no-op and
// the returned end func is also nil-safe.
func (e *Engine) startCreateSpan(wakeCtx context.Context, name, snapID string, bootInput bootInput) (context.Context, oteltrace.Span) {
	if e.tracer == nil {
		return wakeCtx, nil
	}
	attrs := pkgtrace.PlatformIdentityAttributes(bootInput.identity)
	if len(attrs) == 0 {
		attrs = append(attrs,
			attribute.String("app_id", bootInput.appID),
			attribute.String("instance_id", bootInput.insID),
			attribute.String("deployment_id", bootInput.depID),
		)
	}
	if snapID != "" {
		attrs = append(attrs, attribute.String("snap_id", snapID))
	}
	return e.tracer.Start(wakeCtx, name, oteltrace.WithAttributes(attrs...))
}

// endSpan is the nil-safe closer for startCreateSpan's return value.
// Kept as a tiny helper so the call sites read as a defer pair.
func endSpan(s oteltrace.Span) {
	if s != nil {
		s.End()
	}
}

// CapacityTable returns the per-node live-capacity table for
// the ReportCapacity gRPC handler to drive (ADR-025 axis 5).
// The handler calls table.Replace per stream Recv; the chooser
// (PR-2) reads via Lookup.
//
// nil-safe: pre-axis-5 fixtures that bypass NewEngine return nil,
// and the handler treats nil as "no table, drop the wire".
// Production paths always go through NewEngine so the table is
// eagerly initialised.
func (e *Engine) CapacityTable() *nodeCapacityTable { return e.capacityTable }

// CapacitySink returns the table-apply sink the ReportCapacity
// handler invokes per stream Recv (ADR-025 axis 5). The closure
// applies the report to the engine's per-node table; a non-nil
// error aborts the stream (today the closure never errors —
// kept as a func-returning-closure to match the SchedAPI /
// WarmHintSink shape and to give tests a stable seam).
//
// Returning the sink rather than the table itself keeps the
// nodeCapacityTable type unexported in pkg/sched and presents a
// narrow surface to the gRPC layer — the handler cannot read or
// mutate table state outside the per-event Replace path.
//
// nil table (pre-axis-5 fixture) returns a no-op sink.
func (e *Engine) CapacitySink() CapacitySink {
	if e == nil || e.capacityTable == nil {
		return func(CapacityReport) error { return nil }
	}
	return e.capacityTable.CapacitySink()
}

// WithNodeRegistry wires the notification-backed active-node cache. The
// bootstrap snapshot is supplied by cmd/schedd after NewEngine returns.
func (e *Engine) WithNodeRegistry(reg *NodeRegistry) *Engine {
	if e == nil {
		return e
	}
	e.nodeRegistry = reg
	// ADR 20261030100950: the ledger withholds the CPU discount on a node
	// the registry holds under CPU pressure.
	if e.ledger != nil {
		e.ledger.cpuPressured = func(nodeID string, now time.Time) bool { return nodeCPUPressured(reg, nodeID, now) }
	}
	return e
}

// NodeRegistry returns the active-node cache used by placement and observers.
func (e *Engine) NodeRegistry() *NodeRegistry {
	if e == nil {
		return nil
	}
	return e.nodeRegistry
}

// NodeTelemetryCache returns the cache populated by ReportCapacity. The
// instance-stats poller reads this cache at its local projection cadence.
func (e *Engine) NodeTelemetryCache() *NodeTelemetryCache {
	if e == nil {
		return nil
	}
	return e.telemetryCache
}

// TelemetrySink returns the narrow callback used by scheddgrpc to apply a
// complete node telemetry batch. A nil-safe no-op keeps pre-stream fixtures
// compatible.
func (e *Engine) TelemetrySink() TelemetrySink {
	if e == nil || e.telemetryCache == nil {
		return func(string, time.Time, time.Time, []NodeTelemetry) error { return nil }
	}
	return func(nodeID string, sampledAt, receivedAt time.Time, rows []NodeTelemetry) error {
		e.telemetryCache.Replace(nodeID, sampledAt, receivedAt, rows)
		return nil
	}
}

// InstanceBridgeSink returns the callback scheddgrpc uses to record a node's
// instance bridge memory (connection-survival ADR §2) with its telemetry.
func (e *Engine) InstanceBridgeSink() InstanceBridgeSink {
	if e == nil || e.telemetryCache == nil {
		return func(string, time.Time, int64) {}
	}
	return e.telemetryCache.ReplaceInstanceBridge
}

// CPUPressureSink returns the callback scheddgrpc uses to record a node's
// CPU pressure readings (ADR 20261030100950) with its telemetry.
func (e *Engine) CPUPressureSink() CPUPressureSink {
	if e == nil || e.telemetryCache == nil {
		return func(string, time.Time, NodeCPUPressure) {}
	}
	return e.telemetryCache.ReplaceCPUPressure
}

// WithNodeKeyRegistry wires the ADR-053 signature-verification
// registry onto the engine. Called once at startup after
// NewEngine returns; the listener for 'compute_node_changed'
// fires Refresh on every notify. A nil registry disables
// signature verification (pre-slice-3 mode).
//
// Returns the engine so it composes with the NewEngine call:
// `e, err := NewEngine(...).WithNodeKeyRegistry(reg)`.
func (e *Engine) WithNodeKeyRegistry(reg *NodeKeyRegistry) *Engine {
	if e == nil {
		return e
	}
	e.nodeKeys = reg
	return e
}

// NodeKeyRegistry returns the engine's signature-verification
// registry. nil means "verification disabled" — the handler
// accepts every report as in pre-slice-3.
//
// Implements scheddgrpc.SchedAPI.
func (e *Engine) NodeKeyRegistry() *NodeKeyRegistry {
	if e == nil {
		return nil
	}
	return e.nodeKeys
}

// WakeResult is what the gateway needs back from a wake: which instance
// serves the app and which compute_node it lives on
// (issue #98 / ADR-028). The gateway uses NodeID to look up the
// per-node gRPC client in its routing cache and forward via the vmmd
// ForwardHTTP RPC.
//
// The previous shape carried `Addr = host_ip:8080`, an inner-netns
// placeholder reachable only from gatewayd-internal on the local box. Remote
// nodes return `host_ip` from inside a different jailer's netns and
// the gateway cannot dial it. The new shape carries the routable
// identity (the compute_node.id), with the dial target chosen on
// the gateway side from that.
type WakeResult struct {
	admissionBlockers []api.WorkerAdmissionBlocker // Internal evidence for worker recovery; never a scheduling input.
	InstanceID        string
	NodeID            string // compute_nodes.id (uuid), empty only on error
	Method            vmmdpb.WakeMethod
	// StartupOOM: the app ran out of memory while this wake booted it
	// (vmmd WakeResponse.startup_oom). Gateways keep such a wake out of the
	// platform wake SLO. False on the already-running fast path.
	StartupOOM bool
	// SnapshotGrace: the wake cold-booted inside the first
	// api.PlatformWakeSnapshotGrace after its deployment's snapshot on the
	// node stopped being usable. Gateways keep it out of the platform wake
	// SLO while the platform makes the snapshot again.
	SnapshotGrace bool
	// WakeID is the per-wake-attempt correlation handle (gaps analysis
	// 2026-07-23). UUIDv7 minted at Phase 2 before CreateInstance;
	// gatewayd-internal propagates it back to the client as x-faas-wake-id and
	// operators see it on schedule/wake slog calls. On the Phase-1
	// fast path (a second Wake for an already-RUNNING app) this is
	// the wake_id of the wake that brought the instance up — surfaced
	// from the existing row so the gateway's response header carries
	// the same value a cold-wake response would have. On every other
	// path it's the UUIDv7 minted in Phase 2 (gaps analysis
	// 2026-07-23 review finding #1: previous behaviour left the
	// header unset on the fast path, which lost the correlation
	// handle for warm requests).
	WakeID string
	// AtCapacity is set true by AdmitInstance (issue #168) when the
	// app is already at effective max_concurrency and no new instance
	// row was created. The gateway treats this as a benign no-op when
	// it already has ≥1 cached target; the Wire RPC carries the same
	// signal as a typed at_capacity boolean so the gateway never
	// inspects error codes. Always false on Wake (the existing fast
	// path is the only short-circuit there).
	AtCapacity bool
	// Port (issue #460 / ADR-053, PR-C) is the per-deployment
	// runtime port resolved from an explicit override or a persisted
	// source profile. 0 = legacy 8080.
	// On the Phase-1 fast path this comes from a LiveDeployment
	// lookup so the gateway sees the same value AdmitInstance would
	// have produced; on the admit path it comes from bootInput.spec.
	Port int
	// DeploymentID (issue #556 / PR-B) is the live deployment id
	// the new instance was admitted for. The gateway caches it on
	// Target so the per-deployment weighted picker (PGBackend.Pick)
	// routes subsequent requests to the right deployment bucket.
	// Set on every admitted path (Phase-1 fast path reads the
	// deployment from LiveDeployment; admit path from the dep the
	// ledger admit produced). Empty on AtCapacity=true and on
	// errors. Additive per ADR-016 — pre-PR-B callers see empty and
	// the gateway treats that as "single-deployment legacy mode"
	// (Target.DeploymentID empty, picker collapses to today's
	// behaviour).
	DeploymentID string
	// RequestCount (ADR-098 C9) is the per-instance request counter
	// schedd has observed via the batched ReportActivity path. The
	// engine stamps it on the admitted path so the gateway's
	// per-instance cache can show "warming up" vs "warmed" without
	// a second round-trip onto the ledger. Read on the warm-snapshot
	// 5th promotion gate (C10) which gates promotion to the warm
	// tier until the instance has served a meaningful number of
	// requests. 0 on the at-capacity path (no instance was admitted)
	// and on freshly-cold-booted instances (the writer hasn't yet
	// flushed the first batch).
	//
	// Mirrors AdmitInstanceResponse.request_count (tag 9) on the
	// wire — additive per ADR-016, pre-PR callers see 0.
	RequestCount int64
	// Identity is the scheduler-authored deployment and placement metadata
	// for the selected instance. Optional provenance fields remain empty when
	// the deployment source does not provide them.
	Identity api.PlatformIdentity
}

// Wake ensures a running instance for appID and returns its address (spec §4.3
// wake path). Idempotent: an app that already has a RUNNING instance returns it
// without a new boot — this is what lets the gateway's single-flight WakeGate
// hand every coalesced waiter an address. Admission denial returns a *api.Problem
// (capacity / plan concurrency) the gateway maps straight to 503/409.
//
// Lock discipline (commit 2, fixing finding #1 of the M7 audit):
//
//   - Phase 1 — fast path. Under appMu. A second Wake for the same app
//     that races a RUNNING row returns it without a new boot.
//   - Phase 2 — admit window. Under appMu. resolveApp, CreateInstance,
//     emit, ledger.Admit, AppSpec build. Nothing slow.
//   - Phase 3 — DROP THE LOCK around the vmmd RPC. The cold-boot can
//     take up to ColdBootTimeout (35s, spec §6.1) and we must not hold
//     the per-app mutex for the full boot — a reaper Park for the
//     same app, or a second concurrent Wake, would block for that
//     window. The pre-boot state (WAKING or COLD_BOOTING) plus the
//     ledger reservation are the contract: another caller can observe
//     them, but the row is not yet RUNNING so RunningInstanceForApp
//     keeps missing and the second Wake proceeds to its own boot — no
//     double boot race because of the Phase 4 re-read.
//   - Phase 4 — RE-ACQUIRE the lock. Re-read the row under the lock;
//     if the watchdog (commit 3) or a Park stole the state during
//     Phase 3, abort the Wake: release the ledger, destroy the VM we
//     just booted, and surface the error. Otherwise SetInstanceRuntime,
//     transition → RUNNING.
//
// We re-acquire for Phase 4 (rather than commit without the lock)
// because the post-vmmd commit writes a partial row (host_ip, netns,
// guest_uid) and a Park triggered by the reaper reads the row under
// its own appMu; without re-acquiring, the reaper could see a
// partially-written row and act on it.
// Wake ensures a running instance for appID and returns its address (spec §4.3
// wake path). Idempotent: an app that already has a RUNNING instance returns it
// without a new boot — this is what lets the gateway's single-flight WakeGate
// hand every coalesced waiter an address. Admission denial returns a *api.Problem
// (capacity / plan concurrency) the gateway maps straight to 503/409.
//
// Phase 1 is the fast-path shortcut under appMu; missing means the
// shared admitAndDispatch runs Phase 2-4. AdmitInstance (issue #168)
// skips Phase 1 explicitly so a gateway can demand a new instance
// even when others are already RUNNING.
func (e *Engine) Wake(ctx context.Context, appID, deploymentID, scope, trigger string) (WakeResult, error) {
	res, err := e.wake(ctx, appID, deploymentID, scope, trigger)
	// ADR-643: a gateway wake refused for fleet capacity parks one idle
	// instance of another app and retries once.
	if e.parkForCapacity(ctx, appID, trigger, err) {
		res, err = e.wake(ctx, appID, deploymentID, scope, trigger)
	}
	return res, err
}

func (e *Engine) wake(ctx context.Context, appID, deploymentID, scope, trigger string) (WakeResult, error) {
	if scope == "" {
		scope = ScopeFrom(ctx)
	}
	// PR-B (issue #272 / ADR-095): scope-aware Wake. Stamp the
	// scope on the ctx so every downstream helper (resolveApp,
	// loadAPIEnv, LiveDeployment lookup, ledger admit) threads the
	// same value. Empty scope is a no-op for WithScope — the ctx
	// is returned unchanged, so pre-PR-B callers (cron, meterd,
	// e2e) keep byte-identical behaviour.
	ctx = WithScope(ctx, scope)
	scope = ScopeFrom(ctx)
	// ADR-1741: a thaw ticket or an owner cache entry carries the
	// workload-retirement gate's verdict under the app's runtime generation;
	// the gate is read only when the wake goes on to decide from fresh reads.
	if trigger != TriggerDeploymentSmoke && e.gateGuardedByGeneration(ctx, appID, deploymentID) {
		ctx = withDeferredWorkloadGate(ctx, scope)
	} else if err := state.CheckEnvironmentWorkloadAdmission(ctx, e.store, appID, scope); trigger != TriggerDeploymentSmoke && err != nil {
		return WakeResult{}, err
	}
	// ── Phase 1: fast path under appMu ─────────────────────────────
	wakeStarted := time.Now()
	release := e.lockApp(appID)
	// ADR-1740: a frozen VM with a thaw ticket thaws before any read.
	if result, handled := e.thawFromTicketLocked(ctx, appID, deploymentID, scope, wakeStarted); handled {
		release()
		return result, nil
	}
	// A selection taken from a thaw ticket serves only the fast path; the
	// rest of the wake resolves production from fresh reads.
	if selected, ok := wakeEnvironmentFrom(ctx); ok && selected.fromTicket {
		ctx = withoutWakeEnvironment(ctx)
	}
	// One app read serves the standards check, the fast path's tenant and,
	// through the context, admission. It does not depend on the running
	// instance lookup, so the two run at once; their errors are checked in
	// the order they used to run.
	var (
		app                  state.App
		appErr, standardsErr error
		ins                  state.Instance
		insErr               error
	)
	appFromCache := false
	if entry, ok := e.ownerEntryForPhaseOne(ctx, appID, deploymentID, trigger); ok {
		// ADR-1741: the owner cache holds the app (its standards check
		// passed) and the production deployment; only the instances are read.
		app, appFromCache = entry.app, true
		ins, insErr = e.runningInstanceOfDeployment(ctx, appID, entry.dep)
	} else {
		if err := e.checkDeferredWorkloadGate(ctx, appID); err != nil {
			release()
			return WakeResult{}, err
		}
		concurrently(
			func() {
				if app, appErr = e.store.AppByID(ctx, appID); appErr == nil {
					standardsErr = e.checkApplicationStandardAdmission(ctx, app)
				}
			},
			func() { ins, insErr = e.runningInstanceForWake(ctx, appID, deploymentID, scope) },
		)
	}
	if appErr != nil {
		release()
		return WakeResult{}, fmt.Errorf("sched: read application for standard admission: %w", appErr)
	}
	if standardsErr != nil {
		release()
		return WakeResult{}, standardsErr
	}
	// The database cutover barrier is checked where its answer is used:
	// before this path returns a running instance, and in
	// admitAndDispatchWithOptions before a new admission. Checking it here
	// as well cost every wake that goes on to admit a second round trip.
	if err := insErr; err == nil {
		if running := e.readRunningWake(ctx, appID, ins); running.modeMatches {
			if running.barrierErr != nil {
				release()
				return WakeResult{}, running.barrierErr
			}
			if running.depErr != nil {
				release()
				return WakeResult{}, fmt.Errorf("sched: wake: instance deployment: %w", running.depErr)
			}
			release()
			return e.runningWakeResult(ctx, appID, app.AccountID, ins, running.dep), nil
		}
	} else if !errors.Is(err, state.ErrNotFound) {
		// A fenced app reports the barrier, as it did before the lookup.
		if barrierErr := e.checkManagedPostgresAdmission(ctx, appID); barrierErr != nil {
			release()
			return WakeResult{}, barrierErr
		}
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: running lookup: %w", err)
	}
	release()
	// Admission reuses the app read and standards check made above. An app
	// from the owner cache is not handed on: admission either uses the
	// cache under its generation guard or reads the app afresh.
	if !appFromCache {
		ctx = withWakeApp(ctx, app)
	}
	ctx = withWakeStarted(ctx, wakeStarted)
	// Wake preserves the legacy contract: a ledger refusal surfaces
	// as *api.Problem{Code: CodePlanLimitConcur}. The ledger's
	// capacity refusal happens INSIDE admitAndDispatch; we forward
	// rather than lift into the typed AtCapacity result.
	var res WakeResult
	var err error
	if deploymentID != "" {
		res, err = e.admitAndDispatchWithOptions(ctx, appID, deploymentID, string(state.InstanceModeNormal), trigger, false, false)
	} else {
		res, err = e.admitAndDispatch(ctx, appID, trigger, false)
	}
	if booted, ok := e.awaitBootingInstanceForWake(ctx, app.AccountID, appID, deploymentID, scope, err); ok {
		return booted, nil
	}
	return res, err
}

// A wake can reuse only its selected deployment's running instance. Unscoped
// wakes select production; explicit scopes select their own lane. An exact
// retained-release wake can use a zero-weight deployment without borrowing
// another revision's instance.
func (e *Engine) runningInstanceForWake(ctx context.Context, appID, deploymentID, scope string) (state.Instance, error) {
	var (
		dep           state.Deployment
		err           error
		instances     []state.Instance
		instancesErr  error
		instancesRead bool
	)
	selected, haveSelection := wakeEnvironmentFrom(ctx)
	haveSelection = haveSelection && selected.reusableFor(appID) &&
		(deploymentID == "" || deploymentID == selected.deployment.ID)
	if haveSelection {
		// Reusing an instance of the selection made for this wake routes no
		// differently than the gateway's cached target; admission re-resolves.
		dep, deploymentID = selected.deployment, selected.deployment.ID
	} else {
		// The app's live instances do not depend on the deployment selected,
		// so they are read beside it instead of one round trip after it.
		concurrently(
			func() {
				switch {
				case deploymentID != "":
					dep, err = e.store.DeploymentByID(ctx, deploymentID)
				case scope == "":
					dep, err = state.ResolveProductionDeployment(ctx, e.store, appID)
				default:
					dep, err = e.store.LiveDeploymentForScope(ctx, appID, scope)
				}
			},
			func() { instances, instancesErr = e.liveInstancesForApp(ctx, appID) },
		)
		instancesRead = true
		if deploymentID == "" {
			deploymentID = dep.ID
		}
	}
	if err != nil {
		return state.Instance{}, err
	}
	if err := checkWakeEnvironmentDeployment(ctx, appID, deploymentID); err != nil {
		return state.Instance{}, err
	}
	if dep.AppID != appID || dep.Status != state.DeployLive || scope != "" && normalizedDeploymentScope(dep.Scope) != normalizedDeploymentScope(scope) {
		return state.Instance{}, state.ErrNotFound
	}
	if prior, ok := wakeEnvironmentFrom(ctx); ok && !haveSelection {
		owner, err := e.runtimeScalingStateForDeployment(ctx, prior.app, dep)
		if err != nil {
			return state.Instance{}, err
		}
		if err := checkWakeEnvironmentOwner(ctx, owner); err != nil {
			return state.Instance{}, err
		}
	}
	if !instancesRead {
		instances, instancesErr = e.liveInstancesForApp(ctx, appID)
	}
	if instancesErr != nil {
		return state.Instance{}, instancesErr
	}
	for _, instance := range instances {
		// ADR-732: a running fork shares the live deployment but never
		// serves a wake; skipping it lets the wake find a real replica.
		if instance.DeploymentID == deploymentID && instance.State == string(state.StateRunning) && !state.NeverServes(instance.Mode) &&
			e.instanceNodeServes(ctx, instance.NodeID) {
			return instance, nil
		}
	}
	return state.Instance{}, state.ErrNotFound
}

// requestedWakeIDKey carries an API-minted wake correlation id through the
// restart notification. Ordinary wakes continue to mint their UUIDv7 inside
// the admission window; restarts use this key so the 202 response can expose
// the same id that schedd stamps on the new instance and wake events.
type requestedWakeIDKey struct{}

type restartCall struct {
	done chan struct{}
	out  CoordOutcome
	err  error
}

func withRequestedWakeID(ctx context.Context, wakeID string) context.Context {
	if wakeID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestedWakeIDKey{}, wakeID)
}

func requestedWakeID(ctx context.Context) string {
	wakeID, _ := ctx.Value(requestedWakeIDKey{}).(string)
	return wakeID
}

// RestartApp parks every live instance for an app, then ensures one fresh
// instance is awake from the snapshot just captured.
func (e *Engine) RestartApp(ctx context.Context, appID, wakeID string) (CoordOutcome, error) {
	return e.restartApp(ctx, appID, wakeID, false)
}

// RefreshRuntimeConfig rolls live deployments onto processes booted with the
// current environment and secrets. Replacements become ready before stale
// instances leave service; stale process memory is never captured.
func (e *Engine) RefreshRuntimeConfig(ctx context.Context, appID, wakeID string) (CoordOutcome, error) {
	return e.restartApp(ctx, appID, wakeID, true)
}

// RefreshRuntimeConfigForEnvironment refreshes resident workloads in one
// environment. A parked environment stays cold; its next ordinary wake uses
// the committed configuration. Legacy refresh requests still cover all scopes.
func (e *Engine) RefreshRuntimeConfigForEnvironment(ctx context.Context, appID, wakeID, scope string) (CoordOutcome, error) {
	if !api.ValidProjectEnvironmentSlug(scope) {
		return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: invalid environment %q", scope)
	}
	return e.restartApp(context.WithValue(ctx, runtimeRefreshScopeKey{}, scope), appID, wakeID, true)
}

// Keep refresh selection separate from the ordinary wake context: a scoped
// wake context must not silently narrow a legacy application-wide refresh.
type runtimeRefreshScopeKey struct{}

// restartApp serializes both restart policies behind the same app-level and
// notification single-flight. EnsureWake retains the existing admission,
// ownership, wake-correlation, and rate-limit behavior for the replacement.
//
// This is invoked by schedd after apid emits app_changed{kind:"restart"} or
// the durable runtime_config_restart event. Apid claims the app lifecycle;
// schedd owns every instance transition and VM operation. The normal restart
// snapshots before waking again; a runtime-config refresh rolls through fresh
// capacity and drains stale VMs without snapshotting them.
func (e *Engine) restartApp(ctx context.Context, appID, wakeID string, refreshRuntimeConfig bool) (out CoordOutcome, err error) {
	if e == nil || appID == "" {
		return CoordOutcome{}, fmt.Errorf("sched: restart app: empty app id")
	}
	// app_changed is delivered through pg_notify, so retries and duplicate
	// notifications are expected. Coalesce them before doing any VM work.
	e.restartMu.Lock()
	if e.restartInFlight == nil {
		e.restartInFlight = make(map[string]*restartCall)
	}
	if e.restartCompleted == nil {
		e.restartCompleted = make(map[string]completedRestart)
	}
	if wakeID != "" && e.restartCompleted[appID].wakeID == wakeID {
		e.restartMu.Unlock()
		return CoordOutcome{}, nil
	}
	if call, ok := e.restartInFlight[appID]; ok {
		e.restartMu.Unlock()
		select {
		case <-call.done:
			return call.out, call.err
		case <-ctx.Done():
			return CoordOutcome{}, ctx.Err()
		}
	}
	call := &restartCall{done: make(chan struct{})}
	e.restartInFlight[appID] = call
	e.restartMu.Unlock()
	defer func() {
		e.restartMu.Lock()
		call.out, call.err = out, err
		if err == nil && out.Instance != nil && wakeID != "" {
			now := time.Now()
			e.restartCompleted[appID] = completedRestart{wakeID: wakeID, at: now}
			e.pruneCompletedRestartsLocked(now)
		}
		close(call.done)
		delete(e.restartInFlight, appID)
		e.restartMu.Unlock()
	}()

	// The owner gate mirrors EnsureWake/ParkApp in split-node deployments.
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return CoordOutcome{}, fmt.Errorf("sched: restart app: load app %s: %w", appID, err)
	}
	if !e.ownsApp(app) {
		if refreshRuntimeConfig {
			return CoordOutcome{}, fmt.Errorf("sched: runtime config restart: app %s is owned by node %s: %w", appID, app.NodeID, ErrAppOwnedByAnotherNode)
		}
		return CoordOutcome{}, nil
	}
	if app.Status != state.AppActive && app.Status != state.AppEvictedCold {
		// Deleted or otherwise non-live apps cannot be restarted.
		return CoordOutcome{}, nil
	}
	if err := e.checkApplicationStandardAdmission(ctx, app); err != nil {
		return CoordOutcome{}, err
	}
	if refreshRuntimeConfig {
		out, err = e.refreshRuntimeConfigRolling(ctx, appID, wakeID)
		idle := errors.Is(err, errRuntimeRefreshIdle)
		if idle {
			// Nothing runs the previous credentials, so a pending rotation
			// is complete (ADR-20261110120000).
			err = nil
		}
		if err == nil && (out.Instance != nil || idle) && wakeID != "" {
			if rotations, ok := e.store.(state.ObjectS3CredentialRotationStore); ok {
				if finishErr := rotations.FinalizeObjectS3CredentialRotationsForApp(ctx, appID, wakeID); finishErr != nil {
					return out, fmt.Errorf("sched: retire previous object-storage credentials for app %s: %w", appID, finishErr)
				}
			}
			if rotations, ok := e.store.(state.ManagedPostgresBindingRotationStore); ok {
				if finishErr := rotations.FinalizeManagedPostgresBindingRotationsForApp(ctx, appID, wakeID); finishErr != nil {
					return out, fmt.Errorf("sched: retire previous managed PostgreSQL credentials for app %s: %w", appID, finishErr)
				}
			}
		}
		if err == nil && out.Instance != nil && e.audit != nil {
			e.audit.Emit(ctx, "app.runtime_config_restarted", &app.AccountID, map[string]any{
				"app_id": appID, "slug": app.Slug, "wake_id": out.Instance.WakeID, "fresh": true,
			})
		}
		return out, err
	}

	release := e.lockApp(appID)
	app, err = e.store.AppByID(ctx, appID)
	if err != nil {
		release()
		return CoordOutcome{}, fmt.Errorf("sched: restart app: reload app %s: %w", appID, err)
	}
	if app.Status == state.AppActive {
		parked := state.AppEvictedCold
		if _, err := e.store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &parked}); err != nil {
			release()
			return CoordOutcome{}, fmt.Errorf("sched: restart app: park app %s: %w", appID, err)
		}
	} else if app.Status != state.AppEvictedCold {
		release()
		return CoordOutcome{}, nil
	}
	instances, err := e.liveInstancesForApp(ctx, appID)
	if err != nil {
		release()
		return CoordOutcome{}, fmt.Errorf("sched: restart app: list instances %s: %w", appID, err)
	}
	for _, candidate := range instances {
		fresh, readErr := e.store.InstanceByID(ctx, candidate.ID)
		if readErr != nil {
			if errors.Is(readErr, state.ErrNotFound) {
				continue
			}
			release()
			return CoordOutcome{}, fmt.Errorf("sched: restart app: reload instance %s: %w", candidate.ID, readErr)
		}
		switch state.State(fresh.State) {
		case state.StateRunning, state.StateWarm:
			if state.State(fresh.State) == state.StateWarm {
				continue
			}
			if parkErr := e.snapshotAndPark(ctx, fresh); parkErr != nil {
				release()
				return CoordOutcome{}, fmt.Errorf("sched: restart app: park instance %s: %w", fresh.ID, parkErr)
			}
		case state.StateWaking, state.StateColdBooting:
			if destroyErr := e.timedDestroy(ctx, fresh.NodeID, fresh.ID, DestroyTimeout); destroyErr != nil {
				release()
				return CoordOutcome{}, fmt.Errorf("sched: restart app: destroy instance %s: %w", fresh.ID, destroyErr)
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
		}
	}
	// A parked app wakes through the lifecycle claim, which also clears its
	// recoverable deployment parks; any other status is set as before.
	if _, err := compareAndSetAppStatus(ctx, e.store, appID, state.AppEvictedCold, state.AppActive); err != nil {
		release()
		return CoordOutcome{}, fmt.Errorf("sched: restart app: wake parked app %s: %w", appID, err)
	}
	active := state.AppActive
	if _, err := e.store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &active}); err != nil {
		release()
		return CoordOutcome{}, fmt.Errorf("sched: restart app: reactivate app %s: %w", appID, err)
	}
	release()

	out, err = e.EnsureWake(withRequestedWakeID(ctx, wakeID), appID, TriggerAppRestart)
	if err == nil && out.Instance != nil && e.audit != nil {
		auditKind := "app.restarted"
		e.audit.Emit(ctx, auditKind, &app.AccountID, map[string]any{
			"app_id":  appID,
			"slug":    app.Slug,
			"wake_id": out.Instance.WakeID,
			"fresh":   false,
		})
	}
	return out, err
}

func (e *Engine) destroyForRuntimeConfigRestart(ctx context.Context, instance state.Instance) error {
	if err := e.timedDestroy(ctx, instance.NodeID, instance.ID, DestroyTimeout); err != nil {
		return err
	}
	changed, err := e.transitionWithKindCAS(ctx, instance.ID, instance.AppID, state.StateStopped,
		"runtime_config_restart", "runtime_configuration_changed")
	if err != nil {
		return err
	}
	if !changed {
		current, readErr := e.store.InstanceByID(ctx, instance.ID)
		if readErr != nil {
			return readErr
		}
		if state.State(current.State) != state.StateStopped {
			return fmt.Errorf("instance state remained %s", current.State)
		}
	}
	e.ledger.Release(instance.ID)
	return nil
}

func (e *Engine) wakeInstanceModeMatchesApp(ctx context.Context, appID string, ins state.Instance) bool {
	var dep state.Deployment
	var depErr error
	if ins.DeploymentID != "" {
		dep, depErr = e.store.DeploymentByID(ctx, ins.DeploymentID)
	}
	return e.wakeInstanceModeMatchesDeployment(ctx, appID, ins, dep, depErr)
}

// wakeInstanceModeMatchesDeployment is wakeInstanceModeMatchesApp over the
// instance's deployment row (and its read error), read by the caller.
func (e *Engine) wakeInstanceModeMatchesDeployment(ctx context.Context, appID string, ins state.Instance, dep state.Deployment, depErr error) bool {
	app, err := state.App{}, depErr
	if err == nil || ins.DeploymentID == "" {
		app, err = state.AppForInstanceDeployment(ctx, e.store, ins, dep)
	}
	if err != nil {
		e.log.Warn("sched: wake: pinned app lookup for instance mode failed", "app", logsanitize.Field(appID), "instance", ins.ID, "err", logsanitize.FieldAny(err))
		return false
	}
	if instanceModeMatchesApp(app, ins) {
		return true
	}
	e.log.Info("sched: wake: running instance mode does not match app; reconciling", "app", logsanitize.Field(appID), "instance", ins.ID, "instance_mode", normalizedInstanceMode(ins.Mode), "app_mode", instanceModeForApp(app))
	return false
}

// EnsureWake (ADR-098/375) is the coordinated wake entry point. The scope on
// ctx selects an environment; unscoped callers select production. Calls share
// an outcome only within the selected deployed generation. Cold bursts fan
// out when that environment's existing and in-flight capacity is insufficient.
//
// Three phases for the leader:
//
//  1. Reserve a slot in the wake coordinator (under wakeCoord.mu only).
//  2. Defer Complete() so all five completion paths in e.Wake
//     (engine.go:1435 ledger refusal, :1818 re-read failure, :1823
//     state-stolen, :1830-1831 record-runtime, :1892 commit) hand
//     their outcome to followers via one source of truth.
//  3. Run e.Wake. The deferred Complete fires when the function
//     returns, regardless of which path it took.
//
// Followers block on their assigned leader's Complete and inherit its outcome.
//
// Lock discipline: wakeCoord.mu is acquired and released BEFORE
// e.lockApp(appID) is touched. The defer-close pattern keeps the
// decrement site count at one — no hand-placed release at any of the
// five completion paths.
//
// Errors that surface to the caller:
//
//   - ErrQueueFull: per-app follower cap exceeded.
//   - ErrAppDeleted: the app was deleted while we were waiting.
//   - ctx.Err(): the caller's ctx was cancelled before the leader finished.
//   - leader's *api.Problem: ledger / chooser / store error.
//   - nil: the wake succeeded; Outcome.Instance is populated.
func (e *Engine) EnsureWake(ctx context.Context, appID, trigger string) (CoordOutcome, error) {
	return e.EnsureWakeCapacity(ctx, appID, trigger, 1)
}

// Prewarm restores a bounded amount of capacity for a scheduled demand
// window. It uses the normal bounded burst admission in batches, calculating
// the delta from the selected environment's ledger count so count means a
// target capacity rather than
// "count more instances". Every admission still passes the normal ledger,
// placement, plan, RAM and wake-rate gates. The returned count is the number
// of instances actually admitted.
func (e *Engine) Prewarm(ctx context.Context, appID string, count int) (int, error) {
	if count <= 0 {
		return 0, nil
	}
	if e == nil || e.ledger == nil {
		return 0, fmt.Errorf("sched: prewarm: admission ledger unavailable")
	}
	selected, err := e.resolveWakeEnvironment(ctx, appID, nil)
	if err != nil {
		return 0, err
	}
	ctx = withWakeEnvironment(ctx, selected)
	current := selected.concurrency(e.ledger)
	remaining := count - current
	if remaining <= 0 {
		return 0, nil
	}
	admitted := 0
	for remaining > 0 {
		batch := remaining
		if batch > api.ScaleUpMaxBurstPerTick {
			batch = api.ScaleUpMaxBurstPerTick
		}
		results, err := e.AdmitInstances(ctx, appID, ScopeFrom(ctx), TriggerPrewarm, batch)
		batchAdmitted := 0
		for _, result := range results {
			if !result.AtCapacity && result.InstanceID != "" {
				batchAdmitted++
			}
		}
		admitted += batchAdmitted
		remaining -= batchAdmitted
		// AdmitInstances returns successful sibling results alongside the
		// first error. Count those before propagating the error so the intent
		// records a partial success and the reaper keeps the admitted floor.
		if err != nil {
			return admitted, err
		}
		if batchAdmitted == 0 || batchAdmitted < batch {
			break
		}
	}
	return admitted, nil
}

// EnsureWakeCapacity shares the existing wake coordinator and accepts a bounded
// desired-capacity hint from a coalesced gateway burst. Followers inherit the
// leader's actual results; unmet demand is reconciled by their ordinary path.
func (e *Engine) EnsureWakeCapacity(ctx context.Context, appID, trigger string, desired int) (CoordOutcome, error) {
	return e.ensureWake(ctx, appID, "", func(leaderCtx context.Context) ([]WakeResult, error) {
		return e.wakeInitialCapacity(leaderCtx, appID, trigger, desired)
	})
}

// EnsureWakeForDeployment preserves the accepted target while sharing the
// parked-app lifecycle, rollback and wake coordination used by public traffic.
// Each accepted deployment keeps its own policy and coordinator key across
// a live deployment cutover.
func (e *Engine) EnsureWakeForDeployment(ctx context.Context, appID, deploymentID, scope, trigger string) (CoordOutcome, error) {
	return e.ensureWake(WithScope(ctx, scope), appID, deploymentID, func(leaderCtx context.Context) ([]WakeResult, error) {
		result, err := e.Wake(leaderCtx, appID, deploymentID, scope, trigger)
		return []WakeResult{result}, err
	})
}

func (e *Engine) ensureWake(ctx context.Context, appID, deploymentID string, wake func(context.Context) ([]WakeResult, error)) (CoordOutcome, error) {
	if e == nil || e.wakeCoord == nil {
		return CoordOutcome{}, fmt.Errorf("sched: EnsureWake: engine not fully constructed")
	}
	markPreWake(ctx, preWakeEnsureStarted)
	// Multi-host safety cluster PR-5 / audit F4 (Layer 1 — owner gate):
	// refuse the wake if the app is owned by another schedd in the
	// fleet. This is the SAME check that lives in
	// choosePlacementLocked (engine.go:~2483), lifted earlier in the
	// pipeline so a foreign-owned app fails-fast at entry rather than
	// consuming a slot in the wakeCoord queue. The two layers (queue
	// refusal here + placement refusal in choosePlacementLocked) are
	// deliberately redundant — choosePlacementLocked still gates the
	// chooser so a stale app.NodeID can't slip through via a direct
	// choosePlacement call that bypasses EnsureWake.
	//
	// Empty ownerNodeID preserves the single-box dev path (the
	// synthetic default-local row has no NodeID constraint). Empty
	// app.NodeID is the legacy non-shared case (an app never pinned
	// to a node); the engine's chooser places it on the local box.
	selected, loadedApp, ok := e.ticketedWakeEnvironment(ctx, appID, deploymentID)
	if !ok {
		app, err := e.store.AppByID(ctx, appID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return CoordOutcome{}, fmt.Errorf("sched: EnsureWake: load app %q: %w", appID, err)
		}
		if err == nil && !e.ownsApp(app) {
			return CoordOutcome{}, fmt.Errorf(
				"sched: EnsureWake: app %q owned by node %q, this schedd owns %q — refusing (run on the owning box): %w",
				appID, app.NodeID, e.ownerNodeID, ErrAppOwnedByAnotherNode,
			)
		}
		if err == nil {
			if checkErr := e.checkApplicationStandardAdmission(ctx, app); checkErr != nil {
				return CoordOutcome{}, checkErr
			}
			loadedApp = &app
		}
		selected, err = e.resolveWakeEnvironmentForDeployment(ctx, appID, loadedApp, deploymentID)
		if err != nil {
			return CoordOutcome{}, err
		}
		if err := e.checkFinancialBudgetAdmission(ctx, selected.app, selected.deployment.ID); err != nil {
			return CoordOutcome{}, err
		}
		selected.admissionChecked = true
	}
	markPreWake(ctx, preWakeEnvironmentReady)
	ctx = withWakeEnvironment(ctx, selected)
	coordinatorKey := selected.coordinatorKey()
	call, isLeader, err := e.wakeCoord.Enter(coordinatorKey, e.wakeFanoutForEnvironment(selected))
	if err != nil {
		return CoordOutcome{}, err
	}
	// Follower path: block on the leader's outcome. The leader's
	// Complete() is the single source of truth.
	if !isLeader {
		out := call.Await(ctx)
		e.wakeCoord.Release(coordinatorKey, call)
		return out, nil
	}
	markPreWake(ctx, preWakeLeader)
	// Leader path: run e.Wake on a detached ctx bounded by
	// wakeLeaderBudget so a cancelled triggering request cannot kill
	// the in-flight boot. The deferred Complete is the single
	// decrement site for all five completion paths inside e.Wake.
	//
	// Detach cancellation and the caller deadline while retaining request-scoped
	// correlation values. Using context.Background here dropped the request ID
	// after the gateway -> schedd gRPC hop, so queue/admit/boot events could not
	// be joined to the customer-visible x-faas-request-id. The wake still
	// outlives the triggering request and remains bounded by wakeLeaderBudget.
	//
	//nolint:contextcheck // detachment is the coordinated-wake invariant.
	leaderCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), e.wakeLeaderBudget())
	defer cancel()
	// The coordinator deliberately detaches from the triggering request, but
	// preserves the restart correlation id while doing so.
	leaderCtx = withRequestedWakeID(leaderCtx, requestedWakeID(ctx))
	out := CoordOutcome{}
	lifecycleChanged := false
	wakeTransitions, hasWakeTransitions := e.store.(state.AppWakeTransitionStore)
	var wakeTransition state.AppWakeTransition
	rollbackWake := func() {
		if !lifecycleChanged {
			return
		}
		if hasWakeTransitions && wakeTransition.ID != "" {
			if _, abortErr := wakeTransitions.AbortAppWakeTransition(context.WithoutCancel(leaderCtx), wakeTransition.ID); abortErr != nil {
				e.log.Warn("sched: roll back failed app wake transition", "app", logsanitize.Field(appID), "transition", wakeTransition.ID, "err", abortErr)
			}
			return
		}
		_, _ = compareAndSetAppStatus(context.WithoutCancel(leaderCtx), e.store, appID, state.AppActive, state.AppEvictedCold)
	}
	defer func() {
		call.Complete(out)
		e.wakeCoord.Release(coordinatorKey, call)
	}()
	// Claim the parked -> active lifecycle before booting. This makes a later
	// explicit park win the race: park changes active back to evicted_cold and
	// its scheduler notification destroys any in-flight instance. Only the
	// coordinator leader can claim, so concurrent/replayed wakes produce one
	// lifecycle event.
	if loadedApp != nil && loadedApp.Status == state.AppEvictedCold {
		if hasWakeTransitions {
			wakeTransition, lifecycleChanged, err = wakeTransitions.BeginAppWakeTransition(leaderCtx, appID)
		} else {
			lifecycleChanged, err = compareAndSetAppStatus(leaderCtx, e.store, appID, state.AppEvictedCold, state.AppActive)
		}
		if err != nil {
			out.Err = fmt.Errorf("sched: EnsureWake: activate parked app: %w", err)
			return out, out.Err
		}
	}
	//nolint:contextcheck // leader wake uses the detached, TTL-bounded context.
	results, err := wake(leaderCtx)
	if err != nil {
		rollbackWake()
		out.Err = err
		return out, err
	}
	// AtCapacity (issue #168) — the engine admits benignly (no error)
	// but no instance was created. Returning an empty-but-non-nil
	// Instance would have the gRPC server emit a phantom 200 with
	// zero-valued fields; the gateway fast-path would treat that as
	// "wake succeeded with empty IDs" and re-attempt the same backend
	// query. Forward the typed sentinel so the gateway retries
	// against the existing live targets (per the AdmitInstance
	// AtCapacity contract).
	if len(results) == 0 || results[0].AtCapacity {
		rollbackWake()
		out.Err = ErrAtCapacity
		if refusesRequestWake(selected.app, instanceModeForApp(selected.app)) {
			out.Err = ErrNoRequestListener
		}
		return out, out.Err
	}
	var verifyStarted time.Time
	if lifecycleChanged {
		verifyStarted = time.Now()
		lifecycle, readErr := state.ReadAppWakeLifecycle(leaderCtx, e.store, appID)
		if readErr != nil {
			out.Err = fmt.Errorf("sched: EnsureWake: %w", readErr)
			return out, out.Err
		}
		if lifecycle.Status != state.AppActive || lifecycle.InactiveOwner != nil {
			_, parkErr := e.ParkApp(context.WithoutCancel(leaderCtx), appID)
			if lifecycle.InactiveOwner != nil {
				out.Err = errors.Join(ErrPermanentWake, lifecycle.InactiveOwner, parkErr)
			} else {
				out.Err = errors.Join(ErrPermanentWake, api.NewProblem(http.StatusConflict, api.CodeConflict,
					"App was parked during wake", "the newer park request took precedence"), parkErr)
			}
			return out, out.Err
		}
	}
	out.Instance = coordinateWakeResult(results[0])
	for _, result := range results[1:] {
		out.Additional = append(out.Additional, coordinateWakeResult(result))
	}
	if lifecycleChanged && out.Instance != nil {
		completionStarted := time.Now()
		eventRecorded := false
		payload := map[string]any{
			"app_id":      appID,
			"slug":        loadedApp.Slug,
			"status":      state.AppActive,
			"instance_id": out.Instance.InstanceID,
			"wake_id":     out.Instance.WakeID,
			"occurred_at": time.Now().UTC(),
		}
		if hasWakeTransitions && wakeTransition.ID != "" {
			completion, completeErr := state.CompleteReadyAppWake(
				leaderCtx, wakeTransitions, wakeTransition.ID, out.Instance.InstanceID, out.Instance.WakeID,
			)
			if completeErr != nil {
				e.log.Warn("sched: complete ready app wake transition", "app", logsanitize.Field(appID), "transition", wakeTransition.ID, "err", completeErr)
			} else if completion.Completed {
				eventRecorded = true
				if outbox, ok := e.store.(state.AppWebhookEventOutboxStore); ok && completion.WebhookQueued {
					if _, relayErr := outbox.RelayAppWebhookEventOutboxSource(leaderCtx, state.AppWebhookEventAppWoken, wakeTransition.ID); relayErr != nil {
						e.log.Warn("sched: relay app.woken webhook outbox", "app", logsanitize.Field(appID), "transition", wakeTransition.ID, "err", relayErr)
					}
				}
			} else {
				e.log.Debug("sched: app wake transition no longer current at readiness", "app", logsanitize.Field(appID), "transition", wakeTransition.ID)
			}
		} else if err := webhook.Emit(leaderCtx, e.store, appID, state.AppWebhookEventAppWoken, payload); err != nil {
			e.log.Warn("sched: enqueue app.woken webhook", "app", logsanitize.Field(appID), "wake_id", out.Instance.WakeID, "err", logsanitize.FieldAny(err))
		} else {
			eventRecorded = true
		}
		if eventRecorded && e.audit != nil {
			e.audit.Emit(leaderCtx, "app.woken", &loadedApp.AccountID, payload)
		}
		if e.ops != nil {
			e.observeWakeCompletion(appID, out.Instance.WakeID, completionStarted.Sub(verifyStarted), time.Since(completionStarted))
		}
	}
	return out, nil
}

// Only the leader that claimed the park pays these costs. Completion includes
// any immediate relay and audit before the coordinator releases its followers.
func (e *Engine) observeWakeCompletion(appID, wakeID string, verify, complete time.Duration) {
	exemplar := prometheus.Labels{"wake_id": wakeID}
	if obs, ok := e.ops.WakeRPCDuration(appID, "post_wake_verify").(prometheus.ExemplarObserver); ok {
		obs.ObserveWithExemplar(verify.Seconds(), exemplar)
	}
	if obs, ok := e.ops.WakeRPCDuration(appID, "post_wake_complete").(prometheus.ExemplarObserver); ok {
		obs.ObserveWithExemplar(complete.Seconds(), exemplar)
	}
}

type appStatusCompareAndSetter interface {
	CompareAndSetAppStatus(context.Context, string, state.AppStatus, state.AppStatus) (bool, error)
}

func compareAndSetAppStatus(ctx context.Context, store state.Store, appID string, from, to state.AppStatus) (bool, error) {
	if atomicStore, ok := store.(appStatusCompareAndSetter); ok {
		return atomicStore.CompareAndSetAppStatus(ctx, appID, from, to)
	}
	app, err := store.AppByID(ctx, appID)
	if err != nil {
		return false, err
	}
	if app.Status != from {
		return false, nil
	}
	_, err = store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &to})
	return err == nil, err
}

// AdmitInstance attempts to admit one additional instance for appID,
// bypassing the Phase 1 "return newest RUNNING" shortcut. Returns
// WakeResult{AtCapacity: true} when the app is already at effective
// max_concurrency (issue #168); the gateway treats this as a benign
// no-op when it already has at least one cached target. Other
// admission failures (RAM headroom, chooser error) keep the existing
// FAILED-row shape and surface as *api.Problem.
//
// Phase 2-4 are shared with Wake via admitAndDispatch; the only
// behavioural difference is the missing Phase 1 fast-path so a
// second/third/... capacity slot can be opened on demand, plus the
// liftCapacityToResult=true flag that turns a CodePlanLimitConcur
// ledger refusal into the typed AtCapacity result.
// AdmitInstance is the schedule scale-out primitive (issue #168).
// Bypasses the Phase-1 fast-path so a gateway can demand a new
// instance even when others are already RUNNING. Returns a typed
// AtCapacity result on the benign "already at max_concurrency"
// outcome — see sched.WakeResult.AtCapacity.
//
// deploymentID (issue #556 / PR-C): the optional per-deployment
// wake hint for the wake-fan-out path. Empty falls through to
// the newest live deployment — the legacy single-deployment
// behaviour. Non-empty normally asks the engine to admit on that specific
// live deployment. The authenticated deployment-smoke trigger is the sole
// exception: it may target a snapshotting candidate before cutover.
//
// scope (PR-B / issue #272): the preview scope ("pr-{N}") the
// gateway derived from the inbound Host header. Empty = prod
// (legacy single-deployment behaviour). Stamped on the ctx via
// WithScope so resolveApp / loadAPIEnv read the same value.
func (e *Engine) AdmitInstance(ctx context.Context, appID, deploymentID, scope, trigger string) (WakeResult, error) {
	res, err := e.admitInstance(ctx, appID, deploymentID, scope, trigger)
	if e.parkForCapacity(ctx, appID, trigger, err) ||
		(err == nil && res.AtCapacity && e.parkZeroTrafficSibling(ctx, appID, deploymentID, trigger == TriggerDeploymentSmoke)) {
		res, err = e.admitInstance(ctx, appID, deploymentID, scope, trigger)
	}
	if trigger == TriggerDeploymentSmoke && (res.AtCapacity || err != nil) {
		e.logSmokeRefusal(ctx, appID, deploymentID, res, err)
	}
	return res, err
}

func (e *Engine) admitInstance(ctx context.Context, appID, deploymentID, scope, trigger string) (WakeResult, error) {
	ctx = WithScope(ctx, scope)
	if err := state.CheckEnvironmentWorkloadAdmission(ctx, e.store, appID, ScopeFrom(ctx)); trigger != TriggerDeploymentSmoke && err != nil {
		return WakeResult{}, err
	}
	if trigger == TriggerDeploymentSmoke && deploymentID == "" {
		return WakeResult{}, errors.New("sched: deployment smoke requires deployment_id")
	}
	if deploymentID == "" {
		return e.admitAndDispatch(ctx, appID, trigger, true)
	}
	return e.admitAndDispatchForDeployment(ctx, appID, deploymentID, string(state.InstanceModeNormal), true, trigger)
}

// scaleOutBurstContinuationKey marks the additional members of a single
// signal-driven burst. It is intentionally private: customer-facing wakes can
// never bypass the normal scale-out cooldown. Only AdmitInstances creates this
// marker after its first admission has passed every ordinary gate.
type scaleOutBurstContinuationKey struct{}

// burstPlacementSpreadKey marks sibling admissions that belong to one
// gateway burst. The first admission keeps the warm-affinity hint so it can
// reuse local snapshot/page-cache state; siblings must be allowed to choose
// the least-loaded compute node instead of repeatedly pinning to that hint.
type burstPlacementSpreadKey struct{}

// serviceReplicaPlacementSpreadKey marks admissions made to satisfy a
// service deployment's replica target. Service replicas must be distributed
// by current fleet headroom instead of following the app's sticky-warm hint;
// otherwise every replacement can land on the same compute node and a node
// failure removes the whole service.
type serviceReplicaPlacementSpreadKey struct{}

func withScaleOutBurstContinuation(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, scaleOutBurstContinuationKey{}, true)
	// The existing gRPC BurstContinuation bit is the transport boundary for
	// sibling admissions. Carry placement spread with the same marker so a
	// remote schedd does not silently reintroduce warm-node pinning.
	return context.WithValue(ctx, burstPlacementSpreadKey{}, true)
}

// WithBurstContinuation marks a schedd admission as a continuation of a
// bounded, already-approved burst. The marker is intentionally narrow: it
// bypasses only the per-app scale-out cooldown; every continuation still
// goes through the normal ledger, placement, resource, and boot pipeline.
// The gRPC adapter uses this when carrying Engine.AdmitInstances semantics
// across the process boundary.
func WithBurstContinuation(ctx context.Context) context.Context {
	return withScaleOutBurstContinuation(ctx)
}

// IsBurstContinuation reports whether a schedd admission carries the bounded
// burst continuation marker. It is used by the gRPC boundary tests and by
// adapters that need to preserve the Engine.AdmitInstances contract without
// exposing the private context-key type.
func IsBurstContinuation(ctx context.Context) bool {
	return isScaleOutBurstContinuation(ctx)
}

func isScaleOutBurstContinuation(ctx context.Context) bool {
	value, _ := ctx.Value(scaleOutBurstContinuationKey{}).(bool)
	return value
}

// WithBurstPlacementSpread marks a bounded burst continuation so placement
// ignores sticky warm affinity for that admission. The marker does not bypass
// any capacity, quota, or scheduler gate. WithBurstContinuation also carries
// this marker so the existing gRPC continuation bit preserves the behavior
// across the gateway→schedd process boundary.
func WithBurstPlacementSpread(ctx context.Context) context.Context {
	return context.WithValue(ctx, burstPlacementSpreadKey{}, true)
}

func withServiceReplicaPlacementSpread(ctx context.Context) context.Context {
	return context.WithValue(ctx, serviceReplicaPlacementSpreadKey{}, true)
}

func isBurstPlacementSpread(ctx context.Context) bool {
	value, _ := ctx.Value(burstPlacementSpreadKey{}).(bool)
	return value
}

func isServiceReplicaPlacementSpread(ctx context.Context) bool {
	value, _ := ctx.Value(serviceReplicaPlacementSpreadKey{}).(bool)
	return value
}

func isPlacementSpread(ctx context.Context) bool {
	return isBurstPlacementSpread(ctx) || isServiceReplicaPlacementSpread(ctx)
}

// IsBurstPlacementSpread reports whether a scheduler admission is a sibling
// of a bounded gateway burst. It is exposed for gRPC adapters and boundary
// tests; the marker only changes warm-affinity preference, never capacity
// enforcement.
func IsBurstPlacementSpread(ctx context.Context) bool {
	return isBurstPlacementSpread(ctx)
}

// AdmitInstances admits a bounded desired-capacity burst for one app. The
// first admission uses the ordinary wake gates, including the customer's
// scale-out cooldown. Remaining admissions are marked as continuations of the
// same already-approved burst, so they do not serialize behind that cooldown.
// Every instance still passes through the normal per-node placement, ledger,
// rate-limit, attestation, and vmmd paths; the method only batches the trigger
// intent and never grants capacity beyond the ledger.
//
// The first admission is performed synchronously to establish the policy
// decision. Continuations run in parallel, bounded by
// api.ScaleUpMaxBurstPerTick, so a four-instance cold burst does not multiply
// its vmmd latency unnecessarily. An individual failure does not cancel its
// siblings; successful results are returned along with the first error so the
// trigger can retry the remaining desired capacity on its next tick.
func (e *Engine) AdmitInstances(ctx context.Context, appID, scope, trigger string, count int) ([]WakeResult, error) {
	if count <= 0 {
		return nil, nil
	}
	if count > api.ScaleUpMaxBurstPerTick {
		count = api.ScaleUpMaxBurstPerTick
	}
	ctx = WithScope(ctx, scope)
	if _, selected := wakeEnvironmentFrom(ctx); !selected {
		environment, err := e.resolveWakeEnvironment(ctx, appID, nil)
		if err != nil {
			return nil, err
		}
		ctx = withWakeEnvironment(ctx, environment)
	}
	first, err := e.AdmitInstance(ctx, appID, "", scope, trigger)
	if err != nil {
		return nil, err
	}
	results := []WakeResult{first}
	if first.AtCapacity || count == 1 {
		return results, nil
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
		burstCtx = WithBurstPlacementSpread(withScaleOutBurstContinuation(ctx))
	)
	for i := 1; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, admitErr := e.AdmitInstance(burstCtx, appID, "", scope, trigger)
			mu.Lock()
			defer mu.Unlock()
			if admitErr != nil {
				if firstErr == nil {
					firstErr = admitErr
				}
				return
			}
			results = append(results, result)
		}()
	}
	wg.Wait()
	return results, firstErr
}

// AdmitMirrorInstance (issue #72 / ADR-133 / ADR-125 PR-A3) is
// the mirror-admission entry point the gateway's per-request
// dispatch goroutine calls after the source deployment's
// response has been returned to the customer. The flow:
//
//  1. admitAndDispatchForDeployment — the same wake path the
//     customer-facing trigger uses, with mode='mirror' stamped
//     on the new instances row via the helper's mode parameter
//     (PR-A3 code-review fix #6 — single INSERT, no INSERT+UPDATE
//     race window). The mode='mirror' flag is what tells
//     pkg/meter/sampler.go and pkg/sched/reaper.go to skip the
//     row: the sampler never bills the customer for the shadow
//     VM (skip on mode='mirror'), and the reaper never
//     idles-reaps because mirror VMs self-park on request
//     completion (skip on mode='mirror' — the reaper expects a
//     normal idle park, not the mirror goroutine's explicit
//     ParkInstance).
//
//  2. The per-rule concurrent-mirror-VM cap (PR-A3 code-review
//     fix #3) lives on the GATEWAY Handler, not here — see
//     pkg/gateway/handler.go::mirrorSlots + tryAcquireMirrorSlot.
//     The cap reflects "VMs in flight" through round-trip
//     complete (the goroutine releases on its own defer), not
//     "admit attempts". Holding the slot here would release
//     microseconds after the wake command is sent, well before
//     the mirror VM is done serving.
//
// scope: empty for A3 (mirror rules don't carry a preview scope
// — the source deployment's scope flows through the customer
// wake, not the mirror). trail: empty for A3 (the audit emit
// shape for mirror is a follow-on; A3 logs the dispatch via the
// gateway's structured-log call).
//
// Errors:
//
//   - any error from admitAndDispatchForDeployment — propagated
//     from the wake path (RAM headroom, store error, etc.).
//     The gateway wraps the relevant cap-at-max branch into
//     sched.ErrMirrorSlotAtCapacity when the slot is exhausted.
func (e *Engine) AdmitMirrorInstance(ctx context.Context, appID, mirrorRuleID, mirrorDeploymentID string) (WakeResult, error) {
	// PR-A3 code-review fix #3 — the per-rule concurrent-mirror-VM
	// cap lives on the GATEWAY Handler (mirrorSlots + tryAcquireMirrorSlot).
	// The cap reflects "VMs in flight" through round-trip complete
	// (the goroutine releases on its own defer), not "admit attempts".
	// Holding the slot here would release microseconds after the wake
	// command is sent, well before the mirror VM is done serving.
	_ = mirrorRuleID
	// PR-A3 code-review fix #6 — single INSERT with mode='mirror'.
	// admitAndDispatchForDeployment's mode parameter is threaded
	// straight into CreateInstanceWithMode, so the row is created
	// in one shot instead of INSERT mode='normal' then UPDATE to
	// mode='mirror' (the latter had a race window readable by
	// sampler / reaper between INSERT and UPDATE).
	return e.admitAndDispatchForDeployment(ctx, appID, mirrorDeploymentID, string(state.InstanceModeMirror), false, TriggerMirror)
}

// ErrMirrorSlotAtCapacity (issue #72 / ADR-133 / ADR-125 PR-A3) is the
// sentinel the gateway's dispatchMirror goroutine returns when
// the per-rule cap is reached. As of PR-A3 code-review fix #3,
// the slot lives on the GATEWAY Handler (mirrorSlots +
// tryAcquireMirrorSlot), not on this engine — schedd just stamps
// mode='mirror' on the new instances row. The gateway wraps this
// sentinel via fmt.Errorf("%w", sched.ErrMirrorSlotAtCapacity)
// when its per-rule counter is at cap. The dispatch goroutine
// translates this to a ledger row with status_diff=true + metric
// gateway_mirror_dispatched_total{result="cap_at_max"} and
// otherwise drops the request on the floor. NOT a real failure —
// the customer's source response was already returned; mirror
// is best-effort by design.
var ErrMirrorSlotAtCapacity = errors.New("sched: mirror slot at capacity")

// ErrAppOwnedByAnotherNode marks a wake refused because another node's
// schedd owns the app. Every schedd hears an explicit app wake; the owner
// serves it, so for the others this is expected, not a failure.
var ErrAppOwnedByAnotherNode = errors.New("app owned by another node")

// AdmitInstanceForDeployment is the floor-trigger entry point that
// admits a specific deployment (issue #557 closure / ADR-074).
// The signature differs from AdmitInstance by accepting an explicit
// deploymentID; the floor trigger's per-deployment sweep threads the
// deployment it wants woke. Ordinary explicit callers are constrained to a
// live deployment. The authenticated deployment-smoke trigger may target a
// snapshotting candidate so it can prove readiness before the live pointer
// moves; no other trigger receives that exception.
//
// The empty-deploymentID case is the legacy AdmitInstance path: the
// caller falls through to AdmitInstance (which resolves the live
// deployment internally). Pass empty rather than resolving to
// LatestDeployment — the trigger must NOT silently wake a
// superseded deployment.
//
// scope (PR-B / issue #272): threaded through the same way as
// AdmitInstance; the floor trigger's scope is derived from the
// app it's reconciling and must match the per-app scope ledger so
// an over-cap prod app cannot drain a preview (or vice versa).
func (e *Engine) AdmitInstanceForDeployment(ctx context.Context, appID, deploymentID, scope, trigger string) (WakeResult, error) {
	ctx = WithScope(ctx, scope)
	if deploymentID == "" {
		// ADR-123: thread the trigger through to AdmitInstance so the
		// empty-deploymentID branch (which routes through
		// admitAndDispatch and emits BootStarted/BootCompleted) carries
		// the caller's closed-enum value. The deploymentID-set branch
		// below uses admitAndDispatchForDeployment, which carries the
		// explicit deployment through the complete boot lifecycle.
		return e.AdmitInstance(ctx, appID, "", scope, trigger)
	}
	return e.admitAndDispatchForDeployment(ctx, appID, deploymentID, string(state.InstanceModeNormal), true, trigger)
}

// admitAndDispatchForDeployment mirrors admitAndDispatch but threads
// a specific deploymentID through to the ledger. Resolution of the
// app + account + limits still happens via resolveApp; only the
// deployment is overridden. If the override deployment is not eligible, the
// call returns {AtCapacity: true} — the trigger's next sweep re-evaluates.
// Deployment smoke is allowed to select a snapshotting candidate before its
// atomic promotion; every other caller still requires a live row.
//
// P1A asymmetry note: this path (the floor trigger / fan-out /
// per-deployment wake) bypasses Engine.admitGate by design. The
// canonical per-app cap enforcement is NodeLedger.Admit
// (pkg/sched/admission.go:225-228), which fires inside
// ledger.Admit below. The PR-C invariant pinned at
// pkg/sched/invariants_property_test.go:68
// (TestProperty_EngineWake_RespectsMaxConcurrency) requires
// "ledger caps, not lock caps" — both admitAndDispatch (wake path,
// :1191) and admitAndDispatchForDeployment (this function) feed
// into the same ledger write. As a consequence, the per-deployment
// path cannot emit schedd_scale_up_decisions_total{outcome ∈
// {cooldown_held, min_floor_already, overage_cap_reached}} from
// the gate — only reject_at_cap surfaces, via the ledger's
// *api.Problem{Code: CodePlanLimitConcur} return. Documenting this
// here so a future reviewer doesn't try to "fix" it by routing the
// deployment path through the gate (which would require either
// collapsing the two cap-enforcement layers or duplicating the
// ledger write).
func (e *Engine) admitAndDispatchForDeployment(ctx context.Context, appID, deploymentID, mode string, liftCapacityToResult bool, trigger string) (WakeResult, error) {
	return e.admitAndDispatchWithOptions(ctx, appID, deploymentID, mode, trigger, liftCapacityToResult, true)
}

// admitAndDispatch is the shared Phase 2–4 body used by both Wake and
// AdmitInstance. It takes the per-app lock once for Phase 2, drops it
// across the slow vmmd RPC (Phase 3), and re-acquires for the
// post-boot commit (Phase 4). Callers must NOT hold appMu; the helper
// manages the lock itself.
//
// Distinct from Wake's Phase 1: AdmitInstance skips the "return newest
// RUNNING row" shortcut so each call either admits a new instance or
// returns AtCapacity=true. The Phase 1 shortcut is preserved on Wake
// by the wrapper above.
//
// liftCapacityToResult controls the admission-failure branch:
//
//   - true (AdmitInstance): a CodePlanLimitConcur ledger refusal
//     becomes WakeResult{AtCapacity: true}, nil. The unattached row
//     is deleted; no FAILED row is written. The gateway treats this
//     as a no-op when it already has ≥1 cached target.
//
//   - false (Wake): the same CodePlanLimitConcur refusal surfaces
//     as *api.Problem so the existing wake contract is preserved
//     bit-for-bit. The row falls back to the legacy "transition to
//     FAILED, return problem" path.
func (e *Engine) admitAndDispatch(ctx context.Context, appID, trigger string, liftCapacityToResult bool) (WakeResult, error) {
	return e.admitAndDispatchWithOptions(ctx, appID, "", string(state.InstanceModeNormal), trigger, liftCapacityToResult, false)
}

// admitAndDispatchWithOptions is the single admission-to-vmmd pipeline. The
// previous per-deployment helper stopped after inserting a COLD_BOOTING row
// and admitting it into the ledger, leaving the floor path with no Create*
// RPC and no Phase 4 commit. Explicit deployment callers still bypass the
// request wake gates as before, but now share the complete boot lifecycle.
func (e *Engine) admitAndDispatchWithOptions(ctx context.Context, appID, deploymentID, mode, trigger string, liftCapacityToResult, bypassGates bool) (WakeResult, error) {
	// ADR-20261022184531: a wake its node refuses before starting the VM is
	// re-placed on another node.
	return e.admitWithWakeFailover(ctx, appID, mode, func(ctx context.Context) (WakeResult, error) {
		used := new(bool)
		result, err := e.admitAndDispatchOnce(withOwnerCacheUse(ctx, used), appID, deploymentID, mode, trigger, liftCapacityToResult, bypassGates)
		if *used && errors.Is(err, state.ErrConflict) {
			// ADR-1741: an admission decided from the owner cache found its
			// entry stale: the admission insert refused the moved generation, or
			// a read checked against the entry (the runtime values' owner)
			// disagreed first. Nothing was admitted; decide again from fresh reads.
			e.owners.invalidate(appID, 0)
			e.observeOwnerCache("refused")
			return e.admitAndDispatchOnce(withoutOwnerCache(ctx), appID, deploymentID, mode, trigger, liftCapacityToResult, bypassGates)
		}
		return result, err
	})
}

func (e *Engine) admitAndDispatchOnce(ctx context.Context, appID, deploymentID, mode, trigger string, liftCapacityToResult, bypassGates bool) (WakeResult, error) {
	// A thaw reports how long the shared wake path ran before it was tried.
	wakeStarted := time.Now()
	// Explicit deployment, worker/job and config-restart paths may bypass
	// ordinary request gates; none may bypass a database cutover barrier.
	// The barrier is read while the app is resolved below, and checked
	// before anything resolved is used.
	barrier := make(chan error, 1)
	// ADR-1741: an owner cache entry exists only while the barrier is clear
	// at its generation, and the admission insert rechecks that generation.
	cached, useCache := e.ownerEntryForAdmission(ctx, appID, deploymentID, trigger)
	if !useCache {
		// A wake that held its retirement gate for the cache, and decides
		// from fresh reads after all (a stale entry's retry), runs it now.
		if err := e.checkDeferredWorkloadGate(ctx, appID); err != nil {
			return WakeResult{}, err
		}
	}
	if useCache {
		barrier <- nil
	} else {
		go func(ctx context.Context) { barrier <- e.checkManagedPostgresAdmission(ctx, appID) }(ctx)
	}
	var releaseRestorePressure func()
	defer func() {
		if releaseRestorePressure != nil {
			releaseRestorePressure()
		}
	}()

	// ── Phase 2: admit window, under appMu ──────────────────
	release := e.lockApp(appID)
	locked := time.Now()
	var (
		app    state.App
		acct   state.Account
		limits api.Limits
		dep    state.Deployment
		err    error
	)
	deploymentSmoke := deploymentID != "" && trigger == TriggerDeploymentSmoke
	// A coordinated wake resolved app, account and owner moments ago; only the
	// live deployment is re-read here, so a cutover still fails closed below.
	// An owner cache entry that serves the selection decides instead: its
	// generation guard stands in for that read (ADR-1741).
	selected, reuseSelection := wakeEnvironmentFrom(ctx)
	reuseSelection = reuseSelection && !deploymentSmoke && !useCache && selected.reusableFor(appID)
	if reuseSelection {
		app, acct, limits = selected.app, selected.account, selected.limits
		if deploymentID == "" {
			dep, err = e.resolveLiveDeployment(ctx, appID)
		}
	} else if deploymentSmoke {
		// The authenticated post-readiness smoke runs before the atomic live
		// pointer swap. A first deployment therefore has no live row yet, and a
		// redeploy must continue resolving the old live row for customer traffic.
		// Load only the app/account envelope here; the explicit candidate below
		// is the deployment this private verification request may wake.
		app, acct, limits, err = e.resolveAppAccount(ctx, appID)
	} else if useCache {
		// ADR-1741: the owner cache serves the production reads; the
		// admission insert commits only while their generation holds.
		markOwnerCacheUse(ctx)
		app, acct, limits, dep = cached.resolved, cached.acct, cached.limits, cached.dep
		ctx = state.WithRuntimeGenerationGuard(ctx, appID, cached.generation)
	} else if deploymentID == "" {
		// Read the live pointer here, then check retirement and pinned settings
		// once, after the barrier, alongside scaling. resolveApp would apply
		// the same deployment's policy twice on this path.
		app, acct, limits, err = e.resolveAppAccount(ctx, appID)
		if err == nil {
			dep, err = e.resolveLiveDeployment(ctx, appID)
		}
	} else {
		app, acct, limits, dep, err = e.resolveApp(ctx, appID)
	}
	ctx = forgetWakeApp(ctx)
	if barrierErr := <-barrier; barrierErr != nil {
		release()
		return WakeResult{}, barrierErr
	}
	if err != nil {
		release()
		return WakeResult{}, err
	}
	// An explicit deployment the owner cache serves is the entry's own: its
	// status, app and scope are in the generation the insert will check.
	if deploymentID != "" && !useCache {
		explicitDep, depErr := e.store.DeploymentByID(ctx, deploymentID)
		if depErr != nil {
			release()
			if errors.Is(depErr, state.ErrNotFound) {
				e.refuseExplicitDeployment(appID, deploymentID, deploymentSmoke, "deployment_not_found", "")
				return WakeResult{AtCapacity: true, admissionBlockers: []api.WorkerAdmissionBlocker{{Code: "deployment_unavailable"}}}, nil
			}
			return WakeResult{}, fmt.Errorf("sched: resolve explicit deployment: %w", depErr)
		}
		smokeCandidate := deploymentSmoke && explicitDep.Status == state.DeploySnapshotting
		if explicitDep.AppID != appID || (explicitDep.Status != state.DeployLive && !smokeCandidate) {
			release()
			reason := "deployment_not_wakeable"
			if explicitDep.AppID != appID {
				reason = "deployment_app_mismatch"
			}
			e.refuseExplicitDeployment(appID, deploymentID, deploymentSmoke, reason, string(explicitDep.Status))
			return WakeResult{AtCapacity: true, admissionBlockers: []api.WorkerAdmissionBlocker{{Code: "deployment_unavailable"}}}, nil
		}
		dep = explicitDep
	}
	if err := checkWakeEnvironmentDeployment(ctx, appID, dep.ID); err != nil {
		release()
		return WakeResult{}, err
	}
	var scaling state.RuntimeScalingState
	if reuseSelection && dep.ID == selected.deployment.ID {
		// selected.app already carries this deployment's pinned settings.
		scaling = selected.owner
		app.LastScaleInAt, app.LastScaleOutAt = scaling.LastScaleInAt, scaling.LastScaleOutAt
	} else if useCache && dep.ID == cached.dep.ID {
		// cached.resolved already carries this deployment's pinned settings.
		scaling = cached.scaling
		app.LastScaleInAt, app.LastScaleOutAt = scaling.LastScaleInAt, scaling.LastScaleOutAt
	} else {
		app, scaling, err = e.resolveWakePolicy(ctx, app, dep)
		if err == nil {
			err = checkWakeEnvironmentOwner(ctx, scaling)
			app.LastScaleInAt, app.LastScaleOutAt = scaling.LastScaleInAt, scaling.LastScaleOutAt
		}
	}
	if err == nil {
		app, err = state.AppForDeploymentRuntime(app, dep)
	}
	if err != nil {
		release()
		return WakeResult{}, fmt.Errorf("sched: resolve deployment settings: %w", err)
	}
	environmentKey := runtimeEnvironmentAdmissionKey(scaling.Scope, scaling.EnvironmentID)
	productionEnvironment := reaperProductionScope(scaling.Scope)
	if err := e.checkFinancialBudgetAdmission(ctx, app, dep.ID); err != nil {
		release()
		return WakeResult{}, err
	}
	if err := securityQuarantineErr(dep); err != nil {
		release()
		return WakeResult{}, err
	}
	if mode == "" || mode == string(state.InstanceModeNormal) {
		mode = instanceModeForApp(app)
	}
	// A paused warm-pool row already owns resident RAM and a vmmd lease, so
	// promote it before the ordinary cold/snapshot admission path allocates a
	// second VM. The helper runs under appMu and returns handled=true only after
	// the vmmd resume, ledger promotion, and durable WARM -> RUNNING CAS all
	// succeed; stale candidates are cleaned up and the normal path then remains
	// the safe fallback.
	// ADR-1151: a frozen VM of this deployment thaws in place before a warm
	// VM or a new instance is used; frozen VMs are otherwise only parked.
	if thawed, handled, thawErr := e.promoteFrozenInstanceLocked(ctx, app, acct, limits, dep, mode, wakeStarted); handled || thawErr != nil {
		release()
		return thawed, thawErr
	}
	if promoted, handled, promoteErr := e.promoteWarmInstanceLocked(ctx, app, acct, limits, dep, mode); handled || promoteErr != nil {
		release()
		return promoted, promoteErr
	}

	// PR-D (issue #462): worker-class first-check. Mirrors
	// pkg/sched/reaper.go:170 (workers are reaper-exempt). A
	// worker-class app has no per-request traffic — a wake
	// request is the wrong primitive. The customer-facing surface
	// (apid gate) already rejects PATCH with target.metric=
	// concurrent_requests for a worker app; this gate is the
	// engine-side mirror. Lifts to WakeResult{AtCapacity: true}
	// so the existing AdmitInstance typed-capacity path is
	// reused — no new wakeOutcome, no new metric row. The check
	// fires BEFORE admitGate so the cooldown / reject / min-floor
	// branches are unreachable for worker-class apps.
	// An agents-only app has nothing to boot, whoever asks
	// (ADR-20261223120000 §9).
	if app.Type == state.AppTypeAgents || !bypassGates && refusesRequestWake(app, mode) {
		release()
		e.IncAtCapacity(appID, "wake")
		return WakeResult{AtCapacity: true}, nil
	}

	// PR-0 (ADR-099): wake-rate-limit consult. The throttle lives at
	// the admission layer (here) rather than at the gateway edge
	// (pkg/gateway.Limiter) because the wake path also fires from
	// cron ticks and (post-PR-C) jobs dispatch — neither of which
	// crosses gatewayd-internal. Without this gate, a Scale customer
	// firing `--tasks 1000 --parallelism 100` on a parked app could
	// trigger 100 cold-boots in a single 1 s tick and OOM the control
	// plane (ADR-099 Risk #1; same primitive serves ADR-080 Risk #1).
	//
	// The check fires AFTER the worker-class short-circuit so a
	// worker app's wake budget is not consumed by a request the
	// engine would have rejected anyway, and BEFORE admitGate so a
	// throttled wake neither burns the cooldown clock nor writes an
	// unattached instance row. Branch shape: lifts to
	// WakeResult{AtCapacity: true} so the gateway treats it as a
	// no-op when it already has ≥1 cached target (the existing
	// AdmitInstance typed-capacity path).
	//
	// Per-plan ceiling: api.Limits.WakeBurstPerApp / WakeBurstPerAccount
	// (Free 1/1, Hobby 5/10, Pro 20/30, Scale 100/150 per minute).
	// Fail-closed on unknown plan — mirrors pkg/gateway.Limiter.Allow.
	if !bypassGates && e.wakeLimiter != nil && !isWakeFailoverAlternate(ctx) {
		if !e.wakeLimiter.AllowWakeApp(appID, acct.Plan) || !e.wakeLimiter.AllowWakeAccount(string(acct.ID), acct.Plan) {
			release()
			e.IncAtCapacity(appID, "rate_limit")
			return WakeResult{AtCapacity: true}, nil
		}
	}

	// ADR-20261103131742: an app outside its subject's plan (past the
	// deployed-app limit, oldest kept, or above the plan's RAM) does not
	// wake, on the request path or an explicit deployment, so a plan that
	// ended or shrank does not keep the higher plan's entitlements.
	// Deployment smoke verifies a release and mirror instances are never
	// metered, as for the spend cap.
	if !deploymentSmoke && mode != string(state.InstanceModeMirror) {
		if problem := e.planFitProblem(ctx, app, acct); problem != nil {
			release()
			return WakeResult{}, errors.Join(ErrPermanentWake, problem)
		}
	}

	// PR-C (issue #462): wake-gate consult. Three short-circuit
	// outcomes route to typed errors or AtCapacity=true without
	// touching the ledger or the instances table. The cooldown
	// branch carries the customer's "rate-limit scale-outs" knob;
	// the cold-start discriminator (concurrency > 0) keeps a
	// request-driven wake from being deferred on a freshly-stamped
	// apps.last_scale_out_at column. See admitGate's doc for the
	// branch-by-branch outcome semantics.
	//
	// Wake vs AdmitInstance routing: AdmitInstance (liftCapacityToResult=true)
	// turns the per-app cap rejection into WakeResult{AtCapacity: true},
	// nil so the gateway treats it as a no-op when it already has ≥1
	// cached target. Wake (liftCapacityToResult=false) preserves the
	// existing *api.Problem{Code: CodePlanLimitConcur} wire shape so
	// the gateway's existing 429 handling is unchanged.
	//
	// PR-D (issue #462): splits the cooldown_held branch onto
	// CodeWaitForWarm (503 + Retry-After). The wakeMinFloorAlready
	// branch stays on CodePlanLimitConcur (429) — no scale-out
	// was attempted, the customer's request is asking for a wake
	// that the floor already satisfies.
	var (
		outcome          wakeOutcome
		obsCents         int64
		capCents         int64
		concurrency      int
		atCapacity       bool
		concurrencyLimit int
	)
	if bypassGates {
		concurrency = e.ledger.Concurrency(app.ID)
		// ADR-1162: explicit-deployment admissions (min-instance floors,
		// service replicas, workers, per-deployment wakes) skip the request
		// gates but not the account spend cap; otherwise always-on capacity
		// keeps running past the cap. Deployment smoke verifies a release, so
		// it stays exempt; mirror VMs bill (ADR-20261104145353) and stop at
		// the cap like any other capacity.
		if !deploymentSmoke {
			if reached, observed, capped := e.admitSpendCap(ctx, &app); reached {
				outcome, obsCents, capCents = wakeOverageCapReached, observed, capped
			}
		}
	} else {
		// A peer scheduler or a recovery path can move an instance to a
		// non-resident state without touching this process's in-memory ledger.
		// Reconcile only when the local view would reject at the app cap, so
		// healthy cold wakes keep the existing zero-query fast path.
		// ADR-199: compare against the rollout-aware ceiling so a canary
		// overlap does not trigger a reconcile sweep on every wake.
		if _, _, refused := e.wakeServingCapacity(app, limits, dep.ID, environmentKey, productionEnvironment).refusal(); refused {
			if repaired, reconcileErr := e.reconcileAppAdmission(ctx, app.ID); reconcileErr != nil {
				e.log.Warn("sched: reconcile stale admission before cap decision", "app", app.ID, "err", reconcileErr)
			} else if repaired > 0 {
				e.log.Info("sched: released stale admission before cap decision", "app", app.ID, "instances", repaired)
			}
		}
		outcome, obsCents, capCents, concurrency, atCapacity, concurrencyLimit = e.admitGateForEnvironment(ctx, &app, limits, dep.ID, environmentKey, productionEnvironment)
	}
	if outcome != wakeAdmit {
		release()
		switch outcome {
		case wakeRejectAtCap:
			if liftCapacityToResult {
				e.IncAtCapacity(appID, "wake")
				return WakeResult{AtCapacity: true}, nil
			}
			return WakeResult{}, api.ErrPlanLimitConcurrencyAt(limits, concurrencyLimit, concurrency)
		case wakeCooldownHeld:
			// PR-D: 503 + Retry-After with the cooldown remaining
			// seconds. The customer's plan is fine; their
			// ScaleOutCooldownS is holding the wake. Retry-After is
			// the canonical UX — clients can back off without
			// polling the body alone.
			return WakeResult{}, api.ErrWaitForWarm(
				cooldownSRemaining(&app, time.Now()),
				limits,
				concurrency,
			)
		case wakeMinFloorAlready:
			// No scale-out was attempted (concurrency already
			// at the floor). 429 is the right wire shape — the
			// customer is asking for a wake that the floor already
			// satisfies. PR-D keeps CodePlanLimitConcur here.
			return WakeResult{}, api.ErrPlanLimitConcurrencyAt(limits, concurrencyLimit, concurrency)
		case wakeOverageCapReached:
			// Issue #561: customer's spend cap is at/over the
			// configured monthly ceiling. Lift to
			// CodeAdmissionRefused (HTTP 402; no Retry-After —
			// the cap is a deliberate budget, not back-pressure).
			// AdmitInstance path returns AtCapacity=true so the
			// gateway treats it as a benign no-op when it already
			// has cached targets — the cap is account-scoped, so
			// one over-cap app refusing still leaves other
			// under-cap apps able to admit.
			//
			// obsCents + capCents ride via the gate's return
			// tuple (not Engine state): the lock has been
			// released, so reading them off the Engine would be
			// a -race surface against the next goroutine that
			// hits the gate on the same account.
			if liftCapacityToResult {
				e.IncAtCapacity(appID, "wake")
				return WakeResult{AtCapacity: true, admissionBlockers: []api.WorkerAdmissionBlocker{
					limitBlocker("spend_cap", "cents", obsCents, capCents)}}, nil
			}
			return WakeResult{}, api.ErrAdmissionRefused(obsCents, capCents)
		}
	}

	// Mint the per-wake-attempt correlation handle (gaps analysis
	// 2026-07-23). UUIDv7 is time-ordered so the dashboard's "recent
	// wakes for this app" scan can use the partial index
	// (instances_wake_id_app_idx) without a separate sort. UUIDv7
	// also bakes the unix-ms timestamp into the first 48 bits, which
	// makes operator log scans human-friendly. Minted HERE under the
	// lock so the value threads cleanly through every code path that
	// runs under appMu (Phase 2 INSERT, the bootInput bundle used by
	// Phase 3 / Phase 4, and the final WakeResult). uuid.NewV7
	// returns (uuid.UUID, error); crypto/rand failure is impossible
	// in practice but the code carries the surface — on the
	// essentially-zero error path we fall back to a v4 so a wake is
	// never refused for ID-generation reasons.
	wakeID := requestedWakeID(ctx)
	if _, parseErr := uuid.Parse(wakeID); parseErr != nil {
		wakeID = ""
	}
	if wakeID == "" {
		wakeUUID, err := uuid.NewV7()
		if err != nil {
			// crypto/rand failure should be impossible in practice but
			// the surface exists; fall back to v4 so a wake is never
			// refused for ID-generation reasons. v4 breaks the
			// time-ordering invariant the partial index is built on, so
			// log + counter (review finding #6, gaps analysis
			// 2026-07-23). Any non-zero rate is an alertable condition.
			wakeUUID = uuid.New()
			if e.ops != nil {
				e.ops.WakeIDV4Fallback().Inc()
			}
			e.log.Warn("wake: uuid.NewV7 failed, fell back to v4 — partial index time-ordering broken",
				"app", logsanitize.Field(appID), "err", err)
		}
		wakeID = wakeUUID.String()
	}

	usesSnapshots := instanceModeUsesSnapshots(mode)

	// The snapshot policy and boot payload use the same owned value snapshot.
	// A separate secret-policy read could allow restore and subsequently load
	// an ephemeral secret into an older persistent capture.
	var runtimeValues runtimeDeploymentValues
	if useCache && dep.ID == cached.dep.ID {
		// ADR-1741: built from the entry's reads; the admission insert
		// below commits only while their generation holds.
		runtimeValues, err = buildRuntimeDeploymentValues(app, dep, cached.valueReads, false)
	} else {
		runtimeValues, err = e.loadRuntimeDeploymentValues(ctx, app, dep)
	}
	if err != nil {
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: load runtime values: %w", err)
	}
	if runtimeValues.Snapshot.EnvironmentID != scaling.EnvironmentID {
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: original environment changed during admission: %w", state.ErrConflict)
	}
	ephemeralSecret := runtimeValuesHaveEphemeralSecrets(runtimeValues.Snapshot)
	secretPolicyBlocksSnapshots := ephemeralSecret
	secretPolicyColdReason := ColdReasonEphemeralSecret
	if ephemeralSecret {
		e.log.Info("wake: ephemeral secret disables snapshot restore",
			"app_id", app.ID, "deployment_id", dep.ID)
	}

	// Consult the per-deployment snapshot-miss backoff before touching the
	// snapshot cache. Repeated cache misses must be visible as bounded 503s;
	// silently forcing another cold boot defeats the backoff and can exhaust
	// the node's RAM/capacity under a hot request loop.
	// The gate's and the choice's reads run concurrently; the gate still
	// decides before the choice can retire a snapshot (ADR-1741).
	// Placement's nodes and usage load while the snapshot reads run.
	placementAhead := e.startPlacementPrefetch(ctx, Request{AppID: appID, ownerApp: &app})
	var snapshotReads wakeSnapshotReads
	if !secretPolicyBlocksSnapshots {
		snapshotReads = e.readWakeSnapshotInputs(ctx, dep.ID, string(acct.Plan), true)
	}
	// A release whose instances keep OOMing backs off its wakes instead of
	// cold-booting into the same kill (bug hunt H34).
	if retryAfter, active := e.oomBackoff.active(dep.ID, time.Now()); active && !bypassGates {
		release()
		return WakeResult{}, errWorkloadOOMBackoff(retryAfter)
	}
	var backoff state.Deployment
	var backoffActive bool
	if !secretPolicyBlocksSnapshots {
		backoff, backoffActive = snapshotReads.backoff, snapshotReads.backoffActive
		if backoffErr := snapshotReads.backoffErr; backoffErr != nil {
			e.log.Warn("wake: snapshot backoff gate lookup failed; proceeding without gate", "deployment_id", dep.ID, "err", backoffErr)
		} else if backoffActive && !bypassGates && usesSnapshots && !isWakeFailoverAlternate(ctx) {
			if e.ops != nil {
				e.ops.WakeSnapshotTier("cold_boot_fallback").Inc()
				e.ops.SnapshotBackoffGateOutcome("gated").Inc()
			}
			release()
			return WakeResult{}, api.ErrSnapshotBackoff(snapshotBackoffRetryAfter(backoff.SnapshotMissBackoffUntil))
		}
	}

	// Restore iff a fresh, version-matched snapshot exists; else cold boot
	// (ADR-005: cold boot always works, snapshot is cache). The plan
	// gate (issue #470 / PR A / ADR-055) is consulted here: a
	// Free/Hobby account skips the warm tier and reads the init row
	// directly. The warm row is still on disk for the customer's
	// eventual re-upgrade (sticky-on-downgrade, ADR-055 §5).
	//
	// Issue #470 / PR C / ADR-074: the third return value is the
	// chosen tier ∈ {warm, init, cold_boot_fallback}. Increment the
	// wake-tier-mix counter so the dashboard shows the ratio of warm
	// restores vs init restores vs cold-boot fallbacks. nil-safe
	// accessor (OpsMetrics = nil → no-op).
	choice := wakeSnapshotChoice{tier: wakeTierColdBootFallback, coldReason: ColdReasonNoSnapshot}
	if secretPolicyBlocksSnapshots {
		choice.coldReason = secretPolicyColdReason
	} else {
		choice = e.chooseWakeSnapshotFrom(ctx, snapshotReads, dep, snapshotReads.guestRAMMB(e, dep.ID, app.RAMMB), app.AppProtocol)
	}
	snap, haveSnap, chosenTier, coldReason := choice.snap, choice.ok, choice.tier, choice.coldReason
	if !usesSnapshots {
		// Worker/job state belongs to the running process and must never be
		// resurrected from a request-oriented HTTP snapshot. Their lifecycle
		// contract is cold boot + graceful stop.
		snap = state.Snapshot{}
		haveSnap = false
		chosenTier = "cold_boot_fallback"
		coldReason = ColdReasonInstanceMode
		backoffActive = false
	}
	// ADR-20261031193635 slice 5b: an opted-in branch with no snapshot of
	// its own restores from its lineage parent's credential-free capture and
	// reloads its identity through after_restore. The capture is no
	// snapshots row, so the row-bound steps below skip it.
	branchCapture := false
	if !haveSnap && usesSnapshots && !secretPolicyBlocksSnapshots {
		if captured, ok := e.environmentBranchCaptureSnapshot(ctx, app, dep, snapshotReads.guestRAMMB(e, dep.ID, app.RAMMB)); ok {
			snap, haveSnap, chosenTier, coldReason, branchCapture = captured, true, wakeTierInit, "", true
			e.log.Info("wake: restoring the lineage parent's credential-free capture",
				"app_id", logsanitize.Field(appID), "deployment_id", dep.ID, "capture_id", captured.ID, "parent_deployment_id", captured.DeploymentID)
		}
	}
	if !haveSnap && usesSnapshots && !secretPolicyBlocksSnapshots {
		// Only a deployment that has had a snapshot can be said to have
		// missed one. This avoids starting the exponential backoff on a
		// brand-new cold deployment that never had a cache entry.
		if hasHistory, historyErr := e.store.HasSnapshotHistory(ctx, dep.ID); historyErr != nil {
			e.log.Warn("wake: snapshot history lookup failed", "deployment_id", dep.ID, "err", historyErr)
		} else if hasHistory {
			if coldReason == ColdReasonNoSnapshot {
				// Rows exist but none is usable: every capture was marked
				// stale (or is being deleted) before this wake.
				coldReason = ColdReasonSnapshotsStale
			}
			// A re-placed wake already counted its miss.
			if !isWakeFailoverAlternate(ctx) {
				_, _, _ = e.RecordSnapshotMiss(ctx, dep.ID, backoff.SnapshotMissCount)
			}
		}
		// One line per cold wake of a snapshot-backed app. Without it the
		// timeline says only tier=cold_boot_fallback, never why.
		e.log.Info("wake: no usable snapshot; cold booting",
			"app_id", logsanitize.Field(appID), "deployment_id", dep.ID, "plan", string(acct.Plan),
			"reason", coldReason, "snapshot_id", choice.rejected.ID,
			"snapshot_tier", choice.rejected.Tier, "snapshot_fc_version", choice.rejected.FCVersion,
			"fc_version", e.fcVer, "snapshot_created_at", choice.rejected.CreatedAt)
		e.requestEnvironmentBranchCapture(ctx, app, dep)
	}
	if e.ops != nil {
		if c := e.ops.WakeColdReason(coldReason); c != nil && !haveSnap {
			c.Inc()
		}
		e.ops.WakeSnapshotTier(chosenTier).Inc()
		if backoffActive {
			e.ops.SnapshotBackoffGateOutcome("miss").Inc()
		}
	}

	initState := state.StateColdBooting
	if haveSnap {
		initState = state.StateWaking
	}

	// Multi-node placement (issue #97 / ADR-025 axis 3): pick the
	// compute_node that has the most free headroom and still fits
	// this wake. Single-box fleets degenerate to "always
	// default-local" because the synthetic row carries the legacy
	// 47,600 MB ceiling and there's no other active node to win
	// the tie-break. The chooser is invoked under appMu so a
	// concurrent wake for the same app sees a coherent (fleet,
	// per-node used_mb) view.
	//
	// Sticky-warm affinity (placement scheduler PR, ADR-025): the
	// WarmAffinity hint is read here so a hot app's snapshot + page
	// cache stay warm across reaper cycles (ADR-009). The hint is
	// bias, never a gate — the chooser falls through to
	// least-loaded when the preferred node is saturated. ADR-005
	// (cold boot must always work) is preserved: an empty hint
	// behaves identically to a fresh install.
	var warmHint string
	var snapshotLocalityKnown bool
	if !isPlacementSpread(ctx) {
		warmHint, _ = e.warmAffinity.LastWarmNode(appID)
	}
	var snapshotNodes []string
	if haveSnap && !branchCapture {
		if choice.locality.snapshotID == snap.ID {
			warmHint, snapshotNodes, snapshotLocalityKnown = e.placementHintsFrom(ctx, choice.locality, warmHint)
		} else {
			warmHint, snapshotNodes, snapshotLocalityKnown = e.snapshotPlacementHints(ctx, snap.ID, warmHint)
		}
	}
	// ADR-098 PR-D: connection-aware placement bias. Score is
	// the synchronous read (per ADR §D2 — schedd does NOT
	// LISTEN on data_upstreams_changed). On cache miss, Refresh
	// fires synchronously to populate the entry; on hit, the
	// cached preferredRegion flows through. ok=false → empty
	// PreferredRegion → legacy tie-break. The refresh error is
	// logged + swallowed so a transient DB hiccup doesn't break
	// the legacy chooser.
	//
	// ADR-098 amendment (issue #954): the cache key widens to
	// (appID, deploymentScope) so each deployment reads its own
	// probe bias — staging and prod stay independent. dep.ID
	// is already in scope here; the empty-string fallback at
	// appDeploymentKeyOf covers the cold-path branch where dep
	// is nil (legacy callers).
	upstreamAffinity := e.UpstreamAffinity()
	preferredRegion, _, _ := upstreamAffinity.Score(appID, dep.ID)
	if preferredRegion == "" && upstreamAffinity != nil {
		if rerr := upstreamAffinity.Refresh(ctx, acct.ID, appID, dep.ID); rerr == nil {
			preferredRegion, _, _ = upstreamAffinity.Score(appID, dep.ID)
		} else {
			// best-effort: log at debug, fall through to legacy
			e.log.Debug("upstream affinity refresh failed; using legacy chooser", "app", logsanitize.Field(appID), "err", rerr)
		}
	}
	configuredCPU := appCPUBookingMillicores(app)
	startupCPU := configuredCPU
	if !dep.DisableStartupCPUBoost {
		startupCPU = startupCPUBoostQuota(configuredCPU)
	}
	placementRequest := Request{
		AppID:                      appID,
		Plan:                       acct.Plan,
		RAMMB:                      app.RAMMB,
		VCPU:                       appVCPUs(app),
		CPUMillicores:              startupCPU,
		BookedCPUMillicores:        appCPUBookingMillicores(app),
		MaxConcurrency:             app.MaxConcurrency,
		PreferredNodeID:            warmHint,
		PreferredNodeIDs:           snapshotNodes,
		PrioritizeSnapshotLocality: deploymentSmoke && snapshotLocalityKnown,
		PreferredRegion:            preferredRegion,
		ExcludeNodeIDs:             excludedWakeNodes(ctx),
		SpreadReplicas:             spreadsReplicas(ctx, trigger),
		ownerApp:                   &app,
	}
	placementRequest, err = e.withStaticEgressPlacement(ctx, placementRequest, acct.ID, deploymentStaticEgressIP(app, dep, acct.Plan))
	if err != nil {
		return WakeResult{}, err
	}
	// ADR-20261204195146: a developer layer still uploading boots only where
	// it is.
	placementRequest, err = e.withPendingLayerPlacement(ctx, placementRequest, app, dep)
	if err != nil {
		return WakeResult{}, err
	}
	var placement Placement
	var ins state.Instance
	// ADR-1741: the boot's reads of the app and deployment alone run while
	// the admission does.
	prefetch := e.startBootPrefetch(ctx, app, dep)
	// ADR-1741: the admission insert binds the snapshot-recovery lineage in
	// its own transaction; a store that cannot is bound separately below.
	recoverySnapshotID := snap.ID
	if branchCapture {
		recoverySnapshotID = ""
	}
	recovery := &state.SnapshotRecoveryAdmission{SnapshotID: recoverySnapshotID}
	admitStarted := time.Now()
	restore := haveSnap && snap.StorageKey != ""
	if restore {
		// ADR-20261024225612: restore only where the CPU can carry it.
		restoreSnap := snap
		placementRequest.restoreSnapshot = &restoreSnap
	}
	createInstance := func(admitCtx context.Context, p Placement) (state.Instance, error) {
		// ADR-20261028200212: the insert refuses if a pressure rebalance moved
		// the app after the ownership check above.
		admitCtx = state.WithAppOwnerFence(state.WithSnapshotRecoveryAdmission(admitCtx, recovery), e.ownerNodeID)
		return e.store.CreateInstanceWithMode(admitCtx, appID, dep.ID, string(initState), app.RAMMB, p.NodeID, wakeID, mode)
	}
	ins, placement, releaseRestorePressure, err = e.createWithNodePlacement(withPlacementPrefetch(ctx, placementAhead), placementRequest, restore, createInstance)
	if retry, werr := e.retryPendingLayerPlacement(ctx, &placementRequest, dep.ID, err); werr != nil {
		return WakeResult{}, werr
	} else if retry {
		ins, placement, releaseRestorePressure, err = e.createWithNodePlacement(withPlacementPrefetch(ctx, placementAhead), placementRequest, restore, createInstance)
	}
	if err != nil && restore && isCapacityProblem(err) && e.snapshotExcludesNodes(ctx, snap) {
		// ADR-20261024225612 amendment 1: another CPU platform's live row
		// may restore on the nodes that still have room.
		tried := map[string]bool{snap.CPUPlatform(): true}
		expectedRAMMB := snapshotReads.guestRAMMB(e, dep.ID, app.RAMMB)
		for _, alt := range choice.fallbacks {
			if tried[alt.CPUPlatform()] || e.snapshotRejectionFor(ctx, alt, &dep, expectedRAMMB, app.AppProtocol, nil) != "" {
				continue
			}
			tried[alt.CPUPlatform()] = true
			altSnap := alt
			placementRequest.restoreSnapshot = &altSnap
			recovery = &state.SnapshotRecoveryAdmission{SnapshotID: alt.ID}
			ins, placement, releaseRestorePressure, err = e.createWithNodePlacement(ctx, placementRequest, true, createInstance)
			if err == nil {
				e.log.Info("wake: restoring another CPU platform's snapshot; the first one's nodes are full",
					"app_id", appID, "deployment_id", dep.ID, "snapshot_id", alt.ID, "cpu_platform", alt.CPUPlatform())
				snap = alt
				break
			}
			if !isCapacityProblem(err) {
				break
			}
		}
	}
	if err != nil && restore && isCapacityProblem(err) && e.snapshotExcludesNodes(ctx, snap) {
		// Every node that can restore a live snapshot is full, but a node
		// none of them restores on may have room: cold boot there (ADR-005).
		// Its next park captures a snapshot for that node's platform.
		e.log.Info("wake: no CPU-compatible node has room for the snapshot; cold booting",
			"app_id", appID, "deployment_id", dep.ID, "snapshot_id", snap.ID,
			"snapshot_cpu_template", snap.CPUTemplate, "snapshot_cpu_model", snap.CPUModel, "err", err)
		snap, haveSnap = state.Snapshot{}, false
		initState = state.StateColdBooting
		coldReason = ColdReasonCPUIncompatible
		recovery = &state.SnapshotRecoveryAdmission{}
		placementRequest.restoreSnapshot = nil
		if e.ops != nil {
			if c := e.ops.WakeColdReason(coldReason); c != nil {
				c.Inc()
			}
		}
		ins, placement, releaseRestorePressure, err = e.createWithNodePlacement(ctx, placementRequest, false, createInstance)
	}
	if err != nil {
		release()
		if errors.Is(err, state.ErrAccountWorkerCapacity) {
			e.IncAtCapacity(appID, "wake")
			if liftCapacityToResult {
				return WakeResult{AtCapacity: true, admissionBlockers: []api.WorkerAdmissionBlocker{{Code: "account_worker_limit"}}}, nil
			}
			return WakeResult{}, api.ErrCapacity("The account worker replica limit is reached")
		}
		// ADR-193: a durable per-node refusal is a typed capacity Problem,
		// not a wake failure — the chosen node is full, another may not be.
		// The transaction rolled back, so there is no row to unwind.
		if capErr := e.nodeCapacityProblem(err); errors.Is(err, state.ErrNodeCapacity) {
			return WakeResult{}, capErr
		}
		if errors.Is(err, state.ErrAppOwnerMoved) {
			return WakeResult{}, fmt.Errorf("sched: wake: create instance: %w: %w", ErrAppOwnedByAnotherNode, err)
		}
		return WakeResult{}, fmt.Errorf("sched: wake: create instance: %w", applicationStandardRuntimeProblem(err))
	}
	noteWakePlacement(ctx, placement.NodeID)
	admitted := time.Now()
	if !recovery.Bound() {
		if err := e.bindSnapshotRecovery(ctx, ins, recoverySnapshotID); err != nil {
			_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
			release()
			return WakeResult{}, err
		}
	}
	var provisionalCPUBoostUntil time.Time
	standardCapture, _, err := e.checkedCapturedApplicationStandardAdmission(ctx, ins.ID, app, acct, dep)
	if err != nil {
		_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
		release()
		return WakeResult{}, err
	}
	if startupCPU > configuredCPU {
		startupDeadline := time.Duration(startupDeadlineForApp(app, acct.Plan)) * time.Second
		if startupDeadline <= 0 {
			startupDeadline = 30 * time.Second
		}
		// Keep the CPU peak reserved through the maximum readiness window,
		// vmmd's post-ready tail, and scheduler/RPC recovery margin. Success
		// replaces this conservative deadline with the observed ready window.
		provisionalCPUBoostUntil = time.Now().Add(startupDeadline + fcvm.StartupCPUBoostTailDuration + 30*time.Second)
		if err := e.store.SetInstanceStartupCPUBoostUntil(ctx, ins.ID, &provisionalCPUBoostUntil); err != nil {
			_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
			release()
			return WakeResult{}, fmt.Errorf("sched: wake: persist provisional startup CPU reservation: %w", err)
		}
	}
	// Reserve declared listeners before the ledger and vmmd admission. The
	// mapping is node-local and durable, so a failed boot can release it from
	// the same state-transition path and a scheduler restart can recover the
	// mapping without guessing which host port was in use.
	hostPortRequests := hostPortRequestsForManifest(app.Manifest)
	if err := e.acquireHostPortLeases(ctx, placement.NodeID, ins.ID, hostPortRequests); err != nil {
		_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
		release()
		if errors.Is(err, hostport.ErrExhausted) {
			return WakeResult{}, explainAdmission(api.ErrCapacity("no host ports are available on the selected compute node"),
				api.WorkerAdmissionBlocker{Code: "node_ports"})
		}
		return WakeResult{}, err
	}
	e.emitInstanceChanged(ctx, ins.ID, appID, initState, wakeID)

	if err := e.admitWithStaleRepair(ctx, appID, Request{
		Instance: ins.ID, AppID: appID, DeploymentID: dep.ID, DeploymentScope: dep.Scope, Plan: acct.Plan,
		EnvironmentKey:        environmentKey,
		ProductionEnvironment: productionEnvironment,
		RAMMB:                 app.RAMMB, VCPU: appVCPUs(app), CPUMillicores: configuredCPU, CPUStartupBoostMillicores: startupCPU, CPUStartupBoostUntil: provisionalCPUBoostUntil, MaxConcurrency: app.MaxConcurrency,
		// ADR-199 widens this from the deployment verifier to any rollout
		// overlap: a traffic split or canary stage bringing up a second
		// revision alongside the one already serving needs the same
		// max+1 allowance the smoke verifier has always had. The ledger
		// enforces the +1 bound (admission.go), and per-node RAM/vCPU
		// ceilings are unaffected either way.
		AllowConcurrencyOverlap: ctx.Value(serviceGraphAdmissionKey{}) != true && (trigger == TriggerDeploymentSmoke || trigger == TriggerRuntimeConfigRestart || e.rolloutGrantAppliesForEnvironment(appID, dep.ID, environmentKey, productionEnvironment)),
		NodeID:                  placement.NodeID,
		NodeCeilingMB:           placement.CeilingMB,
		VCPUBudget:              placement.VCPUBudget,
		CPUBudgetMillicores:     placement.CPUBudgetMillicores,
	}); err != nil {
		// Admit failed (capacity / concurrency). The two rejection
		// modes differ in how loudly the engine surfaces them:
		//
		//   - CodePlanLimitConcur (typed capacity): the app is already
		//     at effective max_concurrency. This is the benign
		//     "app_concurrency_reached" outcome AdmitInstance is
		//     designed to ask for; we delete the row and return
		//     AtCapacity=true so the gateway treats it as a no-op
		//     when it already has ≥1 cached target. Issue #168.
		//
		//   - any other *api.Problem (RAM headroom → CodeCapacity, etc):
		//     a real platform failure. Lock the row to FAILED so a
		//     concurrent reader sees a coherent final state, not an
		//     unattached reservation; transitionWithKind records it
		//     as a wake_boot_error rather than a generic state_transition.
		//
		// Wake's existing behaviour is preserved exactly: a Wake that
		// hits CodePlanLimitConcur still returns the *api.Problem
		// (the FastPath's healthy count check should make this
		// unreachable on the Wake path, but the contract is unchanged).
		var prob *api.Problem
		if liftCapacityToResult && errors.As(err, &prob) && prob.Code == api.CodePlanLimitConcur {
			// AdmitInstance asks for one more slot; the ledger says
			// we're already at the cap. Roll the row back without
			// writing FAILED (the row never had a reservation
			// attached — Admit's failure branch never inserted one).
			if delErr := e.store.DeleteInstance(ctx, ins.ID); delErr != nil {
				e.log.Warn("admit: delete unattached row after concurrency cap",
					"app", logsanitize.Field(appID), "instance", ins.ID, "err", delErr)
			}
			e.releaseHostPortLeases(ctx, placement.NodeID, ins.ID)
			release()
			e.IncAtCapacity(appID, "wake")
			return WakeResult{AtCapacity: true, admissionBlockers: admissionBlockers(err)}, nil
		}
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "admit_denied")
		release()
		return WakeResult{}, err // *api.Problem
	}

	// Sticky-warm record: stamp the chosen node so the NEXT wake
	// for this app picks it back up. This happens only after the
	// instance row exists and the ledger has admitted it; a placement
	// rejection must not leave a false warm hint behind.
	//
	// Push-side fanout (ADR-025 axis 4): if the new entry actually
	// changed appID's warm node, broadcast a WarmHintEvent to every
	// gatewayd-internal subscribed via Engine.StreamWarmHints. Same
	// per-app lock guards the cache write + the emit so the gRPC stream
	// observes writes in the same order the cache does. nil
	// broadcaster is a no-op (the test-only path that constructs
	// Engine without NewEngine's eager init).
	_, changed := e.warmAffinity.RecordWakeIfChanged(appID, placement.NodeID)
	if changed && e.warmBroadcaster != nil {
		e.warmBroadcaster.emit(WarmHintEvent{
			AppID:     appID,
			NodeID:    placement.NodeID,
			WrittenAt: time.Now(),
		})
	}

	// AppSpec is built under the lock and treated as immutable below.
	// The boot call uses the same spec — the vmmd side reads it
	// thread-safely without us touching it again.
	// Issue #96 / ADR-025 axis 2 / PR #116: the wake wire carries
	// StorageBackend keys for the base + layer ext4. vmmd resolves
	// them locally via Storage.Get before staging the chroot. The
	// local backend's Get maps the same keys to the same files the
	// legacy *_path fields used, so single-box behaviour is
	// preserved. See pkg/sched/paths.go baseKey / layerKey.
	//
	// PR-B (issue #460 / ADR-053 §Decision 1): env_secrets override
	// filtering happens here, on the wake path. dep.OverrideEnvSecrets
	// (a jsonb blob) is the per-deployment allowlist; pre-PR-B
	// deployments without override columns get the legacy "stage
	// everything for the app" behaviour so tarball/dockerfile paths
	// keep working unchanged.
	//
	// ADR-590: stamp the deployment's original environment on each successful
	// ordinary wake admission. Production also updates its App projection.
	// Best-effort: a stamp failure
	// logs a warning but does NOT roll back the wake — the wake
	// is committed and the next cycle repopulates the stamp. The
	// "stamp miss" direction (stamp UPDATEs after the instance
	// INSERT, and a rare concurrent wake sees NULL on the consult)
	// is the SAFE direction: the wake-gate admitGate consults the
	// stamp BEFORE the insert and bypasses cooldown on NULL.
	//
	// The stamp is a multi-statement transaction (15-64 ms against the
	// control-plane Postgres in production) whose result nothing on this
	// path reads, so it runs while vmmd boots and is joined before runtime
	// publication, the first later step that locks the same rows.
	joinScaleOutStamp := func() {}
	if !bypassGates {
		joinScaleOutStamp = e.startScaleOutStamp(ctx, appID, dep.ID)
	}
	defer joinScaleOutStamp()

	// issue #517 / PR-C / ADR-064 — emit wake.queue_accepted at
	// the Phase 2 admission gate boundary, BEFORE the structured
	// admit timestamp. The customer-facing timeline order is
	// queue_accepted → admitted → boot_started → boot_completed
	// (a wake is "queued" when it passes the lock-window
	// admission, "admitted" when the ledger reservation is
	// confirmed). emit is best-effort and never rolls back the
	// admit. nil opts out (pre-PR-C fixtures).
	var requestID string
	if e.events != nil {
		if fields, ok := wire.FromContext(ctx); ok {
			requestID = fields.RequestID
		}
	}
	if e.events != nil {
		e.events.EmitAsync(ctx, events.QueueAccepted{
			EmitAt:    time.Now().UTC(),
			WakeID:    wakeID,
			AppID:     appID,
			RequestID: requestID,
		})
	}

	// issue #517 / PR-C / ADR-064 — emit wake.admitted on the
	// successful ledger admit. Pairs with wake.queue_accepted and
	// wake.boot_started under the same wake_id so the customer
	// timeline surfaces "queue → admit → boot" as three distinct
	// timestamps. emit is best-effort: a failure is Warn + counter
	// and never rolls back the admit. Subject is the account so a
	// GDPR export can isolate per-account wake timelines.
	if e.events != nil {
		now := time.Now().UTC()
		e.events.EmitAsync(ctx, events.Admitted{
			EmitAt:    now,
			WakeID:    wakeID,
			AppID:     appID,
			RequestID: requestID,
			AccountID: acct.ID,
			Plan:      string(acct.Plan),
		})
	}

	runtimeInputs := runtimeValues.Inputs
	sealedEnv := runtimeValues.MainSecrets
	sidecars, sidecarSecretCandidates, err := e.sidecarsForDeploymentWithValues(ctx, dep, acct.ID, &runtimeValues.Snapshot)
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_sidecars_invalid")
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: load sidecars: %w", err)
	}
	sealedEnv.Candidates, err = mergeSecretDeliveryCandidates(sealedEnv.Candidates, sidecarSecretCandidates)
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_secret_version_changed")
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: sidecar secret versions changed during preparation: %w", err)
	}
	addRuntimeSecretVersions(&runtimeInputs, sealedEnv.Candidates, sealedEnv.AllSecrets)
	addRuntimeSidecarSecretVersions(&runtimeInputs, sidecarSecretCandidates)
	runtimeInputs.SecretRefs = sealedEnv.References
	var snapshotInputs *state.RuntimeConfigInputs
	if branchCapture {
		// The capture's receipt would describe placeholders; the guest
		// acknowledges the branch's own inputs instead.
	} else if receipt := choice.receipt; haveSnap && receipt.snapshotID == snap.ID {
		if receipt.exists {
			captured := receipt.inputs
			snapshotInputs = &captured
		}
	} else if receipts, ok := e.store.(state.RuntimeConfigReceiptStore); ok && haveSnap {
		captured, exists, err := receipts.SnapshotRuntimeConfigReceipt(ctx, snap.ID)
		if err != nil {
			e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_snapshot_receipt_unavailable")
			release()
			return WakeResult{}, fmt.Errorf("sched: wake: read snapshot inputs: %w", err)
		}
		if exists {
			snapshotInputs = &captured
		}
	}
	mainDependencies, err := mainWorkloadDependenciesForDeployment(dep, sidecars)
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_main_dependencies_invalid")
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: load primary workload dependencies: %w", err)
	}
	runtimeValues.APIEnv, err = appendEnvironmentGitOpsServiceBindings(runtimeValues.APIEnv, sealedEnv.Entries, dep)
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_gitops_service_bindings_invalid")
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: load GitOps service bindings: %w", err)
	}
	prefetched := prefetch.wait()
	privateNetwork := prefetched.privateNetwork
	healthcheckPath, healthcheckGRPC, healthcheckGRPCService := startupProbeForApp(dep, app)
	pinnedBase, err := prefetched.baseKey, prefetched.baseKeyErr
	ctx = withBootPrepared(ctx, bootPrepared{instanceID: ins.ID,
		rehearsalRunID: prefetched.rehearsalRunID, haveRehearsal: prefetched.rehearsalErr == nil,
		capture: standardCapture, haveCapture: true})
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_runtime_release_unavailable")
		release()
		return WakeResult{}, err
	}
	pushDelivery, err := e.workerPushDelivery(ctx, app)
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "wake_queue_bindings_unavailable")
		release()
		return WakeResult{}, fmt.Errorf("sched: wake: %w", err)
	}
	app = app.WithAPISandboxEgress()
	spec := AppSpec{
		BaseKey: pinnedBase, LayerKey: layerKey(dep.RootfsKey, dep.ID),
		VCPUCount: int32(appVCPUs(app)), MemSizeMiB: int32(app.RAMMB), CPUMillicores: int32(appCPUMillicores(app)),
		CPUWeight: appCPUWeight(app), CPUUncapped: true,
		EgressMbit: int32(limits.EgressMbit), RequestConcurrency: vmmRequestConcurrency(app, limits),
		// M-3: resolve the optional app override against the account's
		// plan before crossing the scheduler/vmmd boundary.
		StartupDeadlineS:       startupDeadlineForApp(app, acct.Plan),
		DisableStartupCPUBoost: dep.DisableStartupCPUBoost,
		ExecutionMode:          executionModeForApp(app),
		WorkerPushDelivery:     pushDelivery,
		Plan:                   acct.Plan, AccountID: acct.ID,
		AppID: appID, DeploymentID: dep.ID,
		SealedEnv:     sealedEnv.Entries,
		Sidecars:      sidecars,
		MainDependsOn: mainDependencies,
		// Issue #395 / ADR-045: plaintext api_env layer mirrors the
		// sealed secrets surface but stores non-sensitive runtime
		// config. Precedence at the guest layer is "secrets >
		// api_env > manifest_env > os.environ".
		APIEnv: e.withWorkloadS3Env(app, e.withPublicAPIURL(app, appendPlatformIdentity(
			runtimeValues.APIEnv,
			app, dep, acct, placement.NodeID, ins.ID, placement.Region,
		))),
		// ADR-031: surface the per-app egress allowlist on the
		// wake wire. vmmd translates the CIDRs into the per-netns
		// forward chain. Empty slice = no allowlist rule (current
		// behaviour); the apps_changed pg_notify handler at the
		// top of Wake re-reads the app row under a fresh ledger
		// lock, so a PATCH that lands between two wakes takes
		// effect on the next wake. Live instances keep their
		// old netns — same contract as RAMMB and MaxConcurrency.
		EgressAllowlist:             prefixesToCIDRStrings(app.EgressAllowlist),
		EgressPorts:                 app.EgressPorts,
		EgressRevision:              app.EgressAllowlistRevision,
		PrivateNetworkCIDRs:         privateNetwork.CIDRs,
		PrivateNetworkAllowedCIDRs:  privateNetwork.AllowedCIDRs,
		PrivateNetworkFirewallRules: privateNetwork.FirewallRules,
		PrivateNetworkID:            privateNetwork.NetworkID,
		PrivateNetworkAddress:       privateNetwork.Address,
		// ADR-119: customer-supplied static egress IPv4
		// (BYOIP, Scale-only). Empty = no static pin
		// (default behaviour preserved). vmmd sets
		// netns.Config.AccountStaticIP from this value so
		// the per-netns renderer emits a sibling SNAT rule.
		// Plan-gated upstream; the apps_static_egress_ip_key
		// partial unique index (migration 00325) defends at
		// the DB layer. Live instances of the same app keep
		// their old netns — the app_changed pg_notify path
		// fires UpdateStaticEgressIP gRPC to patch them
		// (pkg/sched/egress_drift.go).
		StaticEgressIP:       deploymentStaticEgressIP(app, dep, acct.Plan),
		StaticEgressExcluded: !state.ProductionDeploymentScope(dep.Scope),
		// Issue #460 / ADR-053 (PR-C): per-deployment runtime port
		// resolved from the explicit override or persisted source
		// profile. The host-facing readiness port stays on 8080;
		// vmmd DNATs it to this guest port and the request bridge
		// dials the same target.
		Port: deploymentRuntimePort(dep),
		// Per-deployment HTTP or gRPC readiness selection. Both probe
		// modes target :8080 (ADR-009/portnorm); an empty override
		// keeps the legacy TCP probe.
		HealthcheckPath:          healthcheckPath,
		ProbeHost:                e.probeHostFor(app, dep),
		HealthcheckGRPC:          healthcheckGRPC,
		HealthcheckGRPCService:   healthcheckGRPCService,
		RoutedPortRawTCP:         routedPortRawTCPForApp(dep, app, healthcheckPath, healthcheckGRPC),
		ImageHealthcheckRequired: imageHealthcheckRequiredFromDep(dep),
		ReadinessProbeJSON:       string(dep.OverrideReadinessProbe),
		LivenessProbeJSON:        string(dep.OverrideLivenessProbe),
		QuietPauseAfterMS:        e.quietPauseAfterMSFor(app, mode, privateNetwork.NetworkID),
		IdleLadderEligible:       pauseTierWorkload(app, mode, privateNetwork.NetworkID),
		IdleLadderGuardedPause:   idleLadderGuardedPause(app, mode, privateNetwork.NetworkID),
		// Issue #470 / PR #470-FU-B: per-deployment runner id
		// (e.g. "node22"). Threaded onto the vmmd AppSpec so
		// the framework_ready DGRAM receipt path can label
		// vmmd_guest_framework_warmup_seconds by runner. See
		// buildAppSpec (engine.go:1757) for the same field
		// wired on the (re)build path. Empty falls back to
		// "unknown" in the histogram observer.
		Runtime:     app.Runtime,
		AppProtocol: app.AppProtocol,
	}

	// Capture the boot inputs we need across the unlocked window. These
	// are values (not references) — they remain valid after release.
	// startedAt stamps the wake's accept moment (issue #517 / PR-C /
	// ADR-064) so the boot_started emit + boot_completed emit pair
	// can compute the boot span under the same wake_id. Hoisted
	// here so the timestamp is the same one the boot_started row
	// uses (RequestedAt), and the watchdog's "started_at" anchor
	// stays consistent.
	startedAt := time.Now().UTC()
	bootInput := bootInput{
		preRPC:    preRPCWithPreWake(ctx, events.NewPreRPCTimings(wakeStartedFrom(ctx), wakeStarted, locked, admitStarted, admitted, startedAt), wakeStarted),
		insID:     ins.ID,
		appID:     appID,
		appType:   app.Type,
		depID:     dep.ID,
		initState: initState,
		haveSnap:  haveSnap,
		// A managed cache's running VM holds its data; the captures live
		// before it booted are retired once it runs (retireRestoredCacheCapture).
		managedCache:    runsManagedValkey(dep),
		priorCaptureIDs: priorCaptureIDs(dep, snapshotReads),
		snapID:          snap.ID,
		snapVer:         snap.FCVersion,
		// #96: snap row's canonical StorageBackend key. F-1 on
		// CreateSnapshot guarantees non-empty; an empty value here
		// means a buggy inserter slipped a row past the contract and
		// Phase 3 will fall back to cold boot.
		snapKey:          snap.StorageKey,
		snapCaptureToken: snap.ApplicationStandardCaptureToken,
		snapMemBytes:     snap.MemBytes,
		snapSealedID:     snap.SealedCaptureID,
		snapSealedKey:    string(snap.SealedKey),
		branchCapture:    branchCapture,
		// nodeID is the chosen compute_node from Phase 2. Phase 3
		// threads it through every vmmd RPC so the router dials
		// the right per-target client.
		nodeID:           placement.NodeID,
		identity:         platformIdentity(app, dep, acct, placement.NodeID, ins.ID, placement.Region),
		spec:             spec,
		secretDeliveries: sealedEnv.Candidates,
		secretFence:      sealedEnv.Fence,
		configFence:      runtimeValues.ConfigFence,
		releaseConfig:    runtimeValues.releaseDiffConfig(),
		runtimeInputs:    &runtimeInputs,
		snapshotInputs:   snapshotInputs,
		accountID:        acct.ID,
		// wakeID is the per-wake-attempt correlation handle (gaps
		// analysis 2026-07-23). Carried across the unlocked Phase 3
		// window so the vmmd-failure log path, the state-stolen abort
		// path, and the Phase 4 commit's WakeResult all surface the
		// same value. The row already carries wake_id (CreateInstance
		// stamped it); this is the value the caller observes.
		wakeID:    wakeID,
		startedAt: startedAt,
		// ADR-123: stamp trigger / queued_count / concurrency_at_admit
		// on the bootInput bundle so both the BootStarted and
		// BootCompleted events emit the same snapshot. `concurrency`
		// is the ledger.Concurrency reading returned by admitGate
		// (single read under lock); queuedCount re-reads the same
		// value for wire-shape clarity. trigger is the closed-enum
		// value the caller (Engine.Wake / EnsureWake / AdmitInstance)
		// threaded through.
		//
		// PR-A: atCapacity is the bool computed under the same Phase 2
		// lock at admitGate (true when this admit pushes the ledger
		// to the plan MaxConcurrency ceiling). Stamped on the same
		// bundle so the BootStarted emit picks it up unchanged. The
		// per-deployment path (admitAndDispatchForDeployment, line
		// 1325) bypasses admitGate by design (its own deployment-
		// scoped admit semantics) and surfaces AtCapacity=false on
		// bootInput — the dashboard's recent-wakes view is per-app,
		// not per-deployment.
		trigger:            trigger,
		queuedCount:        concurrency,
		concurrencyAtAdmit: concurrency,
		chosenTier:         chosenTier,
		coldReason:         coldReason,
		atCapacity:         atCapacity,
	}
	bootInput.spec.IdentityReload = branchCapture
	// issue #517 / PR-C / ADR-064 — emit wake.queue_accepted at
	// the boundary between Phase 2 (admit + ledger) and Phase 3
	// (unlocked vmmd RPC). The customer-facing timeline endpoint
	// joins this row to the wake.boot_started / boot_completed /
	// readiness_200 / proxy_first_byte rows that downstream
	// emit sites will write under the same wake_id. nil events
	// opts out (pre-PR-C fixtures) — guarded so the test
	// corpus doesn't need to wire a Platform.
	//
	// NOTE: queue_accepted is now emitted at the admission gate
	// (above) so the customer-facing timeline reads as
	// queue_accepted → admitted → boot_started. The earlier
	// Phase 2→3 boundary emit was redundant.
	release()
	deliveryFinalized := false
	defer func() {
		if !deliveryFinalized {
			e.recordAppSecretDelivery(ctx, bootInput, state.SecretDeliveryFailed, "runtime_start_failed")
		}
	}()

	// ADR-038 / Tier 3 phase 3: cold-boot layer attestation. The
	// layer key in spec is the same key imaged signed in
	// pkg/rootfs/publishExt4 — verify reads the sig from storage
	// and checks ECDSA-P-256 over SHA-256(layer). On mismatch the
	// verifier returns *api.Problem with code=sig_invalid; we
	// transition the deployment to DeployFailed (spec §6 failure
	// path) and surface the same Problem to the caller — the
	// gateway renders it as 503.
	if e.verifier != nil {
		if err := e.verifier.Verify(ctx, spec.LayerKey, "sigs/"+spec.LayerKey+".sig"); err != nil {
			var p *api.Problem
			if errors.As(err, &p) && p.Code == api.CodeSigInvalid {
				e.log.Warn("wake: rejecting tampered layer",
					"app", logsanitize.Field(appID), "layer", spec.LayerKey, "err", err)
				e.transitionWithKind(ctx, bootInput.insID, appID, state.StateFailed, "wake_boot_error", "sig_invalid")
				e.ledger.Release(bootInput.insID)
				return WakeResult{}, err
			}
			if errors.Is(err, storage.ErrNotFound) || errors.Is(err, storage.ErrInvalidKey) {
				problem := e.markRuntimeArtifactMissing(ctx, dep.ID, spec.LayerKey, err)
				e.log.Error("wake: live deployment artifact is unavailable",
					"app", logsanitize.Field(appID), "deployment", dep.ID, "layer", spec.LayerKey, "err", err)
				e.transitionWithKind(ctx, bootInput.insID, appID, state.StateFailed, "wake_boot_error", "artifact_missing")
				e.ledger.Release(bootInput.insID)
				return WakeResult{}, errors.Join(ErrPermanentWake, problem)
			}
			// Transient I/O — fail the boot but don't mark the
			// layer compromised. Same shape as the vmmd
			// round-trip failure path below: transition + release.
			// Wrap in a *api.Problem so gatewayd-internal's writeWakeError
			// sees a Problem (and therefore writes through to the
			// client with Retry-After) instead of falling through
			// to its ErrCapacity fallback that lacks the header
			// (review finding #1a on PR #322). The storage error
			// is logged here, not returned: the problem can reach
			// the app's visitors through the gateway.
			e.log.Warn("wake: verifier i/o error",
				"app", logsanitize.Field(appID), "layer", spec.LayerKey, "err", err)
			e.transitionWithKind(ctx, bootInput.insID, appID, state.StateFailed, "wake_boot_error", "sig_verify_io")
			e.ledger.Release(bootInput.insID)
			return WakeResult{}, api.NewProblem(503, api.CodeCapacity,
				"signature verification storage error",
				"The image signature store could not be read; retry shortly.").
				WithHeader("Retry-After", "5")
		}
	}

	signalAdmissionReady(ctx)

	// ── Phase 3: drop the lock, do the slow vmmd RPC ──────────────
	var out *WakeOutcome
	bootCtx, cancel := context.WithTimeout(ctx, e.budgetForWake(bootInput))
	defer cancel()
	// Issue #555 PR-3: sched.wake span encloses the vmmd RPC. The
	// span's trace_id is the wake_id (uuidv7 → 32-hex), so the
	// gateway-initiated trace continues across the schedd → vmmd
	// boundary. The OTel-to-slog bridge (PR-3) lifts the trace_id
	// onto every log line under bootCtx, giving a single grep key
	// across the schedd engine.
	var wakeSpan oteltrace.Span
	if e.tracer != nil {
		wakeAttrs := pkgtrace.PlatformIdentityAttributes(bootInput.identity)
		wakeAttrs = append(wakeAttrs,
			attribute.String("wake_id", wakeID),
			attribute.String("init_state", string(bootInput.initState)),
		)
		bootCtx, wakeSpan = e.tracer.Start(bootCtx, "sched.wake",
			oteltrace.WithAttributes(wakeAttrs...),
		)
		defer wakeSpan.End()
	}
	// issue #517 bootCtx stamp point: lift the inbound correlation
	// (request_id / invocation_id from gatewayd-internal) and join the
	// engine-minted wake_id / instance_id so a single inbound id
	// carries across the schedd → vmmd boundary.
	inboundCorr, _ := wire.FromContext(ctx)
	bootCtx = wire.WithPlatformIdentity(bootCtx, bootInput.identity)
	bootCorr, _ := wire.FromContext(bootCtx)
	bootCorr.RequestID = inboundCorr.RequestID
	bootCorr.InvocationID = inboundCorr.InvocationID
	bootCorr.AppID = appID
	bootCorr.DeploymentID = bootInput.depID
	bootCorr.InstanceID = bootInput.insID
	bootCorr.NodeID = bootInput.nodeID
	bootCorr.WakeID = wakeID
	bootCorr.Trigger = bootInput.trigger
	bootCorr.TriggerClass = inboundCorr.TriggerClass
	bootCorr.QueuedCount = bootInput.queuedCount
	bootCorr.ConcurrencyAtAdmit = bootInput.concurrencyAtAdmit
	bootCtx = wire.WithContext(bootCtx, bootCorr)
	// issue #517 / PR-C / ADR-064 — emit wake.boot_started at the
	// entry to Phase 3 (the unlocked vmmd RPC). The customer-facing
	// timeline endpoint joins this row to wake.boot_completed /
	// wake.boot_failed / wake.readiness_200 (vmmd-side emit) under
	// the same wake_id. method is "restore" or "cold_boot" so the
	// dashboard can split p50/p95 by wake method without joining
	// the legacy state_transition rows.
	method := "cold_boot"
	if bootInput.haveSnap {
		method = "restore"
	}
	if e.events != nil {
		e.events.EmitAsync(bootCtx, events.BootStarted{
			EmitAt:             time.Now().UTC(),
			WakeID:             bootInput.wakeID,
			AppID:              bootInput.appID,
			InstanceID:         bootInput.insID,
			NodeID:             bootInput.nodeID,
			Method:             method,
			Tier:               bootInput.chosenTier,
			ColdReason:         bootInput.coldReason,
			RequestedAt:        bootInput.startedAt, // best-effort stamp
			Trigger:            bootInput.trigger,
			TriggerClass:       inboundCorr.TriggerClass,
			QueuedCount:        bootInput.queuedCount,
			ConcurrencyAtAdmit: bootInput.concurrencyAtAdmit,
			AtCapacity:         bootInput.atCapacity, // PR-A — see bootInput.atCapacity doc
			PreRPC:             bootInput.preRPC,
		})
	}
	// ADR-097 (P1B): capture the schedd-side wake-phase boundaries.
	//   - rpcStartedAt: the moment just before the vmmd
	//     CreateFromSnapshot / CreateColdBoot RPC fires. Used to
	//     observe admit_to_rpc (gap from bootInput.startedAt) and
	//     rpc_call (gap from rpcStartedAt to RPC return).
	//   - rpcEndedAt: the moment the vmmd RPC returns nil on the
	//     success path. Used to observe rpc_to_running (gap from
	//     rpcEndedAt to the WAKING/COLD_BOOTING → RUNNING
	//     publication below).
	// Capture at the actual call boundaries, before ending its tracing span,
	// releasing restore pressure, persisting the CPU tail or waiting for appMu.
	// Only successful wakes observe these histograms; errors retain their
	// existing BootFailed/BootStarted event timing.
	var rpcStartedAt, rpcEndedAt time.Time
	if bootInput.haveSnap && bootInput.snapKey != "" {
		// #96 / ADR-025 axis 2: read the storage key the snap row
		// carries (imaged stamps it from the snapshot_written
		// payload). The deprecation-window fallback is gone after
		// #96 slice 3: F-1 contract on CreateSnapshot makes an empty
		// StorageKey an error, so by the time a row is reachable
		// here its key is set. If a row ever shows up empty here
		// (e.g. a buggy inserter that bypassed the F-1 contract),
		// the Wake below drops to cold-boot — the same ADR-005
		// fallback vmmdgrpc would apply on the wire. Keeping the
		// branch here means the engine never asks vmmd to restore
		// from an unkeyed snap row.
		//
		// #121 / ADR-025 axis 2 slice 4: populate both vmstate
		// locators. VMStatePath is reconstructed from the
		// deployment ID + SnapDir() so fcvm.Snapshot.Usable()
		// continues to succeed for default-local single-box (the
		// canonical host-path branch the engine relied on
		// pre-#121). VMStateStorageKey is the canonical
		// StorageBackend key — empty for default-local (the
		// helper returns "" so vmmd's host-path branch is taken
		// bit-for-bit), populated for remote nodes so vmmd's
		// storage path is taken. Closing the VMStatePath
		// reconstruction here also fixes the latent
		// cold-boot-regression surfaced during the #121
		// exploration (wake had been sending an empty
		// VMStatePath since migration 23 dropped snapshots.path).
		vmstatePath, vmstateStorageKey := e.snapshotStateLocators(bootInput.nodeID, state.Snapshot{
			DeploymentID: bootInput.depID, StorageKey: bootInput.snapKey,
		})
		// Issue #555 PR-3: vmmd.create_from_snapshot child span.
		// The vmmd-side gRPC stats handler (otelgrpc) starts a
		// server span for the CreateFromSnapshot RPC; this client
		// span is the parent linkage in the trace tree.
		bootCtx, createSpan := e.startCreateSpan(bootCtx, "vmmd.create_from_snapshot", bootInput.snapID, bootInput)
		rpcStartedAt = time.Now()
		out, err = e.createRuntimeWithStandards(bootCtx, bootInput.nodeID, bootInput.insID, string(bootInput.initState), bootInput.spec, &SnapshotRef{
			DeploymentID:                    bootInput.depID,
			FCVersion:                       bootInput.snapVer,
			StorageKey:                      bootInput.snapKey,
			ApplicationStandardCaptureToken: bootInput.snapCaptureToken,
			VMStatePath:                     vmstatePath,
			VMStateStorageKey:               vmstateStorageKey,
			MemBytes:                        bootInput.snapMemBytes,
			CaptureID:                       bootInput.snapSealedID,
			SealedKey:                       bootInput.snapSealedKey,
			SealedCache:                     bootInput.snapSealedKey != "",
		}, false)
		rpcEndedAt = time.Now()
		endSpan(createSpan)
	} else {
		// Either no snap row at all (cold path), or a snap row with
		// an empty StorageKey (F-1 contract violation — fall back to
		// a real cold boot per ADR-005: snapshots are cache, not
		// truth; wake must never depend on a snapshot existing).
		// Issue #555 PR-3: vmmd.create_cold_boot child span.
		bootCtx, createSpan := e.startCreateSpan(bootCtx, "vmmd.create_cold_boot", "", bootInput)
		rpcStartedAt = time.Now()
		out, err = e.createRuntimeWithStandards(bootCtx, bootInput.nodeID, bootInput.insID, string(bootInput.initState), bootInput.spec, nil, false)
		rpcEndedAt = time.Now()
		endSpan(createSpan)
	}
	if releaseRestorePressure != nil {
		releaseRestorePressure()
		releaseRestorePressure = nil
	}
	if err != nil {
		// Boot error path. Release the reservation, transition to
		// FAILED. The transition's own re-read will write the row
		// even though we no longer hold the lock — transition is
		// lock-free by design (it only re-reads + writes one row).
		// Audit-log it under kind="wake_boot_error" so a query for
		// `kind='wake_boot_error'` finds both this and the
		// SetInstanceRuntime-failure case below.
		// The caller's deadline usually is the error: a wake that outlives
		// it fails with the same expired context. Write FAILED on a bounded,
		// detached context, or the row stays WAKING until the watchdog
		// (production-us 2026-10-07: "transition: load instance … context
		// deadline exceeded" after a 10 s restore fallback).
		transitionCtx, transitionCancel := context.WithTimeout(context.WithoutCancel(ctx), DestroyTimeout)
		defer transitionCancel()
		if mode == string(state.InstanceModeMirror) {
			// The gateway's mirror deadline can cancel this RPC after
			// schedd has inserted and admitted the shadow row. The VMMD
			// request may also have created resources before observing
			// cancellation, so schedd owns a bounded, detached destroy and
			// terminal-state write for every failed mirror boot.
			cleanupCtx, cleanupCancel := e.cleanupFailedMirrorAdmission(ctx, bootInput)
			defer cleanupCancel()
			transitionCtx = cleanupCtx
		}
		e.ledger.Release(bootInput.insID)
		// issue #517 / PR-C / ADR-064 — emit wake.boot_failed with
		// the structured reason. The customer-facing timeline pairs
		// this with wake.boot_started under the same wake_id so the
		// "wake took N ms before failing" latency is computable
		// without joining the legacy state_transition rows.
		if e.events != nil {
			e.events.Emit(ctx, events.BootFailed{
				EmitAt:       time.Now().UTC(),
				WakeID:       bootInput.wakeID,
				AppID:        bootInput.appID,
				InstanceID:   bootInput.insID,
				NodeID:       bootInput.nodeID,
				Method:       method,
				Reason:       "vmm_boot_failed",
				FailedAt:     time.Now().UTC(),
				Mirror:       mode == string(state.InstanceModeMirror),
				DeploymentID: bootInput.depID,
			})
		}
		// issue #1059 / ADR-127 §3.6 — schedd-side parity
		// (cluster A commit 3 of the platform-observability
		// mega-PR). The schedd emits schedd_wake_failure_total
		// with reason="vmm_boot_failed" alongside the events
		// emit above. The reason literal is from the closed
		// wakeFailureReasons union (pkg/wire/metrics.go) — the
		// schedd-side audit-reason vocabulary joins the
		// vmmd-side classifier vocabulary so a single dashboard
		// legend covers both. bootInput.appID is the actual app
		// slug — schedd has the app identifier in scope here
		// (the audit-reason emit also references it). e.ops is
		// nil-safe per the field doc comment at engine.go:139 —
		// the guard skips the metric increment in unit tests
		// that don't wire an OpsMetrics.
		if e.ops != nil {
			e.ops.WakeFailure("", bootInput.appID, "vmm_boot_failed").Inc()
		}
		logVMMBootFailure(e.log, bootCtx, bootInput.appID, bootInput.insID, bootInput.wakeID, bootInput.nodeID, method, rpcEndedAt.Sub(rpcStartedAt), err)
		e.transitionWithKind(transitionCtx, bootInput.insID, bootInput.appID, state.StateFailed, "wake_boot_error", "vmm_boot_failed")
		noteWakeBootError(ctx, bootInput.nodeID, err)
		e.noteNodeBoot(bootInput.nodeID, bootInput.appID, err)
		return WakeResult{}, err
	}
	e.noteNodeBoot(bootInput.nodeID, bootInput.appID, nil)
	configuredBootCPU := int(bootInput.spec.CPUMillicores)
	startupBootCPU := configuredBootCPU
	if !bootInput.spec.DisableStartupCPUBoost {
		startupBootCPU = startupCPUBoostQuota(configuredBootCPU)
	}
	var boostUntil time.Time
	if startupBootCPU > configuredBootCPU {
		// vmmd reached readiness inside the RPC. Anchor its tail to the reply,
		// keeping the longer pre-boot reservation until publication commits.
		boostUntil = time.Now().Add(fcvm.StartupCPUBoostTailDuration).UTC().Truncate(time.Microsecond)
	}

	// A restore that fell back to cold boot means the snapshot is bad:
	// mark it stale so the next wake cold-boots directly and the next
	// park re-snapshots. Best-effort — failure here doesn't block the
	// RUNNING transition (the stale snapshot also gets the next-park
	// treatment from snapshotAndPark).
	if bootInput.branchCapture && out.Method == vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		// The branch cold-booted under its own identity. Unless the node
		// was at fault, the app did not reload its identity: stop restoring
		// from the capture, so later wakes pay for one boot, not two.
		if out.RestoreFallbackReason != fcvm.RestoreFallbackNodeLocal {
			e.retireEnvironmentBranchCapture(ctx, bootInput.snapID, "restore fell back to cold boot: "+out.RestoreFallbackReason)
		}
		e.log.Info("wake: credential-free capture restore fell back to cold boot", "app", logsanitize.Field(bootInput.appID), "instance", bootInput.insID,
			"capture_id", bootInput.snapID, "reason", out.RestoreFallbackReason, "wake_id", logsanitize.Field(bootInput.wakeID))
	} else if bootInput.haveSnap && out.Method == vmmdpb.WakeMethod_WAKE_COLD_BOOT && out.RestoreFallbackReason == fcvm.RestoreFallbackNodeLocal {
		// The restore failed for this node's reasons (a full disk, an image or
		// identity it could not read, jail setup): the snapshot is still good
		// for every other node, so it stays live (bug hunt 2026-10-28 B12).
		e.log.Info("wake: restore fell back to cold boot on this node; snapshot kept", "app", logsanitize.Field(bootInput.appID), "instance", bootInput.insID, "node", bootInput.nodeID, "snapshot", bootInput.snapID, "wake_id", logsanitize.Field(bootInput.wakeID))
	} else if bootInput.haveSnap && out.Method == vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		// A catalog-bound fallback still validates its selected capture through
		// receipt acknowledgment and publication. Invalidate after that attempt
		// so our own cache retirement cannot reject a verified cold runtime.
		defer func() {
			if err := e.store.MarkSnapshotStale(ctx, bootInput.snapID); err != nil {
				e.log.Warn("wake: mark snapshot stale", "snapshot", bootInput.snapID, "wake_id", logsanitize.Field(bootInput.wakeID), "err", err)
			}
		}()
		e.log.Info("wake: restore fell back to cold boot", "app", logsanitize.Field(bootInput.appID), "instance", bootInput.insID, "wake_id", logsanitize.Field(bootInput.wakeID))
	}

	// ── Phase 4: re-acquire the lock for the post-vmmd commit ────
	var postRPC events.PostRPCTimings
	tPreCommit := time.Now()
	joinScaleOutStamp()
	tStampJoined := time.Now()
	release2 := e.lockApp(bootInput.appID)
	defer release2()
	tLocked := time.Now()

	// Publish the runtime identity and RUNNING state in one conditional write.
	// The old success path paid for InstanceByID, SetInstanceRuntime, another
	// InstanceByID inside transition, and UpdateInstanceState. Besides adding
	// control-plane latency after a fast SSD restore, that load-then-write shape
	// left a race between the watchdog check and the state update. The CAS makes
	// a stolen state a failure without adding a read to the successful path.
	confirmedInputs := bootInput.runtimeInputs
	releaseConfig := bootInput.releaseConfig
	// An identity-reload restore runs the branch's acknowledged inputs.
	if bootInput.haveSnap && !bootInput.branchCapture && out.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT {
		confirmedInputs = bootInput.snapshotInputs
		releaseConfig = &state.DeploymentRuntimeConfig{}
	}
	bookkeeping := e.publicationBookkeeping(bootInput.insID, bootInput.appID, bootInput.wakeID, bootInput.initState, state.StateRunning, "state_transition")
	fresh, publishErr := e.publishOwnedRuntimeWithStandards(ctx, out, state.RuntimeInstancePublication{
		AccountID: bootInput.accountID, AppID: bootInput.appID, InstanceID: bootInput.insID,
		NodeID: bootInput.nodeID, WakeID: bootInput.wakeID, Fence: bootInput.secretFence, ConfigFence: bootInput.configFence, Inputs: confirmedInputs,
		ExpectedState: string(bootInput.initState), Netns: out.Netns, HostIP: out.HostIP, GuestUID: int(out.LeaseUID),
		Bookkeeping: bookkeeping, ReleaseConfig: releaseConfig,
		StartupCPUBoostUntil: boostUntil,
	})
	tPublished := time.Now()
	if errors.Is(publishErr, state.ErrFinancialBudgetHeld) {
		cleanupErr := e.retireFinancialBudgetRuntime(ctx, state.Instance{ID: bootInput.insID, AppID: bootInput.appID, NodeID: bootInput.nodeID})
		return WakeResult{}, errors.Join(publishErr, cleanupErr)
	}
	if errors.Is(publishErr, state.ErrConflict) {
		if mode == string(state.InstanceModeMirror) {
			_, cleanupCancel := e.cleanupFailedMirrorAdmission(ctx, bootInput)
			defer cleanupCancel()
		} else {
			e.bestEffortDestroy(ctx, bootInput.nodeID, bootInput.insID)
		}
		e.ledger.Release(bootInput.insID)
		actual := "changed or deleted"
		if current, err := e.store.InstanceByID(ctx, bootInput.insID); err == nil {
			actual = current.State
			// A lost environment or changed input fence can reject publication
			// while this exact boot still owns its provisional row. Retire that
			// row without overwriting a watchdog or another wake attempt.
			if current.State == string(bootInput.initState) && current.WakeID == bootInput.wakeID && current.NodeID == bootInput.nodeID {
				if _, err := e.transitionWithKindCAS(ctx, current.ID, current.AppID, state.StateFailed, "wake_boot_error", "record_runtime_failed"); err != nil {
					e.log.Warn("wake: retire rejected runtime publication", "instance", current.ID, "err", err)
				}
			}
		}
		e.log.Warn("wake: state stolen during boot, aborting",
			"app", logsanitize.Field(bootInput.appID), "instance", bootInput.insID, "wake_id", logsanitize.Field(bootInput.wakeID),
			"expected", bootInput.initState, "got", actual, "err", publishErr)
		return WakeResult{}, fmt.Errorf("sched: wake: state stolen by another transition: was %s, now %s", bootInput.initState, actual)
	}
	if publishErr != nil {
		// Booted but unrecordable — destroy to avoid a resource leak,
		// then fail. Best-effort with a hard ceiling: a hung
		// Firecracker can't pin the Wake goroutine forever.
		cleanupCtx := ctx
		if mode == string(state.InstanceModeMirror) {
			var cleanupCancel context.CancelFunc
			cleanupCtx, cleanupCancel = e.cleanupFailedMirrorAdmission(ctx, bootInput)
			defer cleanupCancel()
		} else {
			e.bestEffortDestroy(ctx, bootInput.nodeID, bootInput.insID)
		}
		e.ledger.Release(bootInput.insID)
		// issue #517 / PR-C / ADR-064 — emit wake.boot_failed with
		// the structured reason. Pairs with wake.boot_started under
		// the same wake_id (the prior emit at the Phase 3 entry).
		if e.events != nil {
			e.events.Emit(ctx, events.BootFailed{
				EmitAt:       time.Now().UTC(),
				WakeID:       bootInput.wakeID,
				AppID:        bootInput.appID,
				InstanceID:   bootInput.insID,
				NodeID:       bootInput.nodeID,
				Method:       method,
				Reason:       "record_runtime_failed",
				FailedAt:     time.Now().UTC(),
				Mirror:       mode == string(state.InstanceModeMirror),
				DeploymentID: bootInput.depID,
			})
		}
		// issue #1059 / ADR-127 §3.6 — schedd-side parity
		// (cluster A commit 3). Same WakeFailure increment as
		// the vmm_boot_failed branch above; only the reason
		// literal changes (post-boot SetInstanceRuntime DB write
		// failed instead of pre-boot vmm.* RPC failed). e.ops
		// is nil-safe per the field doc comment at
		// engine.go:139 — the guard skips the metric increment
		// in unit tests that don't wire an OpsMetrics.
		if e.ops != nil {
			e.ops.WakeFailure("", bootInput.appID, "record_runtime_failed").Inc()
		}
		e.transitionWithKind(cleanupCtx, bootInput.insID, bootInput.appID, state.StateFailed, "wake_boot_error", "record_runtime_failed")
		return WakeResult{}, fmt.Errorf("sched: wake: record runtime: %w", applicationStandardRuntimeProblem(publishErr))
	}

	if !boostUntil.IsZero() {
		e.ledger.SetCPUStartupBoostUntil(bootInput.insID, boostUntil)
	}

	// A completed wake proves that the deployment can boot again: a recorded
	// snapshot-miss backoff is cleared so a later miss starts a fresh
	// sequence, without delaying the newly routable target.
	e.recordPublishedInstanceTransition(ctx, fresh, state.StateRunning, bootInput.appID, bootInput.depID, bookkeeping)
	e.retireRestoredCacheCapture(ctx, bootInput)
	// ADR-20261105090246: what the boot proved (its observed workload class
	// and the secrets it delivered) is recorded before the wake answers, or
	// after it when async_wake_finalize is on. Both records are best-effort.
	finalized, characterization := bootInput, out.Characterization
	e.finalizeBootedWake(ctx, func(ctx context.Context) {
		e.recordBootCharacterization(ctx, finalized, characterization)
		e.recordAppSecretDelivery(ctx, finalized, state.SecretDeliveryDelivered, "")
	})
	deliveryFinalized = true
	postRPC = events.NewPostRPCTimings(rpcEndedAt, tPreCommit, tStampJoined, tLocked, tPublished, time.Now())

	// ADR-097 (P1B): observe the three schedd-side wake phases.
	//   - admit_to_rpc = rpcStartedAt - bootInput.startedAt.
	//     Covers the gRPC handler → admitGate → ledger → placement
	//     → bootInput construction window. bootInput.startedAt is
	//     the existing bootInput capture at :1589 — the bootInput
	//     stamp and the events.Platform BootStarted.RequestedAt are
	//     the same moment, so the histogram joins cleanly to the
	//     events table on wake_id.
	//   - rpc_call = rpcEndedAt - rpcStartedAt.
	//     Wall-clock time inside the vmmd Create{FromSnapshot,ColdBoot}
	//     RPC. Cross-process boundary; the only phase that crosses
	//     a node-local socket.
	//   - rpc_to_running = time.Since(rpcEndedAt).
	//     Covers the atomic runtime/RUNNING publish plus notification and
	//     audit emission.
	//
	// All three are observed on the success path only — the error
	// branches above (engine.go:1795-1838) do not produce a
	// successful RUNNING transition and would skew the histogram
	// with failure latencies that the events.BootFailed row already
	// captures. The wake_id is attached as a prometheus.Exemplar on
	// each observation (the third ObserveWithExemplar arg below)
	// so operators can join to gateway_wake_latency_seconds on the
	// gateway side and to the events table.
	if e.ops != nil {
		// wake_id is the per-wake-attempt correlation handle emitted
		// on the events table and on the boot_started / boot_completed
		// SSE channel. Attach it as a prometheus.Exemplar on each
		// phase observation so operators can join metrics to events
		// on the wake_id key without paying the label cardinality cost.
		exemplar := prometheus.Labels{"wake_id": bootInput.wakeID}
		if obs, ok := e.ops.WakeRPCDuration(bootInput.appID, "admit_to_rpc").(prometheus.ExemplarObserver); ok {
			obs.ObserveWithExemplar(
				rpcStartedAt.Sub(bootInput.startedAt).Seconds(),
				exemplar,
			)
		}
		if obs, ok := e.ops.WakeRPCDuration(bootInput.appID, "rpc_call").(prometheus.ExemplarObserver); ok {
			obs.ObserveWithExemplar(
				rpcEndedAt.Sub(rpcStartedAt).Seconds(),
				exemplar,
			)
		}
		if obs, ok := e.ops.WakeRPCDuration(bootInput.appID, "rpc_to_running").(prometheus.ExemplarObserver); ok {
			obs.ObserveWithExemplar(
				time.Since(rpcEndedAt).Seconds(),
				exemplar,
			)
		}
		e.observePreRPCPhases(bootInput.appID, exemplar, bootInput.preRPC)
	}

	// issue #517 / PR-C / ADR-064 — emit wake.boot_completed. The
	// three sibling emits (wake.boot_started, wake.boot_completed,
	// wake.readiness_200 from vmmd) give the customer-facing
	// timeline endpoint span latencies per wake method under the
	// same wake_id. The actual method reported here is
	// vmmd's authoritative observation (`out.Method`), which may
	// differ from the planned `method` above when restore fell
	// back to cold boot (the F-1 stale-snapshot path).
	completedMethod := method
	switch out.Method {
	case vmmdpb.WakeMethod_WAKE_COLD_BOOT:
		completedMethod = "cold_boot"
	case vmmdpb.WakeMethod_WAKE_RESTORE:
		completedMethod = "restore"
	}
	if e.events != nil {
		now := time.Now().UTC()
		// The customer timeline may name the application's failed callback,
		// but must never relay a raw restore error from vmmd.
		restoreFallbackReason := ""
		if out.RequestedMethod == vmmdpb.WakeMethod_WAKE_RESTORE &&
			out.Method == vmmdpb.WakeMethod_WAKE_COLD_BOOT &&
			out.RestoreFallbackReason == fcvm.WakeReasonAfterRestoreFailed {
			restoreFallbackReason = fcvm.WakeReasonAfterRestoreFailed
		}
		e.events.EmitAsync(ctx, events.BootCompleted{
			EmitAt:                now,
			WakeID:                bootInput.wakeID,
			AppID:                 bootInput.appID,
			InstanceID:            bootInput.insID,
			NodeID:                bootInput.nodeID,
			Method:                completedMethod,
			DeploymentID:          bootInput.depID,
			Tier:                  bootInput.chosenTier,
			RestoreFallbackReason: restoreFallbackReason,
			StartedAt:             bootInput.startedAt,
			CompletedAt:           now,
			Trigger:               bootInput.trigger,
			TriggerClass:          inboundCorr.TriggerClass,
			QueuedCount:           bootInput.queuedCount,
			ConcurrencyAtAdmit:    bootInput.concurrencyAtAdmit,
			PostRPC:               postRPC,
		})
	}

	if mode == string(state.InstanceModeMirror) && ctx.Err() != nil {
		// A mirror admission can finish boot after the gateway's deadline
		// and then lose its ScheduleMirror response. If cancellation landed
		// after runtime publication, the ordinary boot-error branches above
		// no longer own cleanup; destroy the now-unreachable VM and close
		// its row before returning the cancellation to the RPC caller.
		cleanupCtx, cleanupCancel := e.cleanupFailedMirrorAdmission(ctx, bootInput)
		defer cleanupCancel()
		e.ledger.Release(bootInput.insID)
		e.transitionWithKind(cleanupCtx, bootInput.insID, bootInput.appID,
			state.StateFailed, "wake_boot_error", "mirror_admission_canceled")
		return WakeResult{}, ctx.Err()
	}

	bootInput.identity.InstanceID = fresh.ID
	bootInput.identity.NodeID = fresh.NodeID
	// A request wake's place in the snapshot grace (api.PlatformWakeSnapshotGrace):
	// the gateway keeps a cold boot inside it out of the platform wake SLO.
	snapshotGrace := mode == string(state.InstanceModeNormal) &&
		e.snapshotGrace.observe(bootInput.depID, fresh.NodeID, coldBootAwaitsSnapshot(bootInput.coldReason, out),
			out.Method == vmmdpb.WakeMethod_WAKE_RESTORE, time.Now())
	return WakeResult{InstanceID: bootInput.insID, NodeID: fresh.NodeID, Method: out.Method, StartupOOM: out.StartupOOM, SnapshotGrace: snapshotGrace, WakeID: bootInput.wakeID, Port: bootInput.spec.Port, DeploymentID: bootInput.depID, RequestCount: fresh.RequestCount, Identity: bootInput.identity}, nil
}

// recordBootCharacterization persists the workload class a cold boot's
// characterize probe observed and audits it (ADR-051 Phase 4 / PR-D).
func (e *Engine) recordBootCharacterization(ctx context.Context, boot bootInput, c api.CharacterizationReport) {
	// ADR-051 Phase 4 / PR-D: persist the workload class the
	// characterize probe observed on the cold boot. On restore we
	// inherit from the apps row (no observation here — the warm
	// path runs the same scan-hint class the original cold boot
	// committed). On cold-boot timeouts the report is empty and we
	// keep the scan-hint class (no row mutation). Best-effort:
	// a failed write doesn't block the RUNNING transition — the
	// class is metadata, not the boot path. The class is part of
	// the runtime configuration this boot's proof covers, so the
	// same write moves the proof to the class it observed (ADR-051
	// amendment 2026-10-22); otherwise the instance could never
	// freeze, thaw or be promoted from the warm pool.
	if c.ObservedClass != "" {
		observedClass := state.WorkloadClass(c.ObservedClass)
		if shouldPersistObservedClass(boot.appType, boot.spec.ExecutionMode, observedClass) {
			if _, err := e.store.RecordObservedWorkloadClass(ctx, boot.accountID, boot.appID, boot.insID, observedClass); err != nil {
				e.log.Warn("wake: record observed workload class", "app", logsanitize.Field(boot.appID), "err", err)
			}
		} else {
			e.log.Warn("wake: ignoring incompatible characterization",
				"app", logsanitize.Field(boot.appID), "app_type", boot.appType,
				"execution_mode", boot.spec.ExecutionMode, "observed_class", observedClass)
		}
		// PR-D review finding #6: emit an `app.characterized` audit
		// row so an operator tailing events can pin the observed
		// class back to the boot that surfaced it. Carries the
		// guest's class hint, the observed port, exit code, and
		// the chosen portnorm rung — enough to reconstruct "why is
		// this app now classed http" from the event log alone
		// (no vmmd slog archaeology). Best-effort per ADR-035:
		// audit.Emit never returns an error and never blocks the
		// RUNNING transition. nil auditor (pre-PR-D fixtures) is
		// tolerated via the nil check.
		if e.audit != nil {
			e.audit.Emit(ctx, "app.characterized", nil, map[string]any{
				"app_id":          boot.appID,
				"wake_id":         boot.wakeID,
				"observed_class":  c.ObservedClass,
				"observed_port":   c.ObservedPort,
				"exit_code":       c.ExitCode,
				"listening_addrs": c.ListeningAddrs,
				"port_norm_mode":  c.PortNormalizationMode,
				"log_tail_chars":  len(c.LogTail),
			})
		}
	}
}

// markRuntimeArtifactMissing closes a live deployment that cannot ever boot
// because its immutable rootfs or signature key is absent. Retrying the same
// content-addressed key cannot heal it; a redeploy is the customer action.
// The write is detached from a cancelled request and bounded so the durable
// state does not depend on the caller keeping its HTTP connection open.
func (e *Engine) markRuntimeArtifactMissing(ctx context.Context, deploymentID, layer string, cause error) *api.Problem {
	problem := api.NewProblem(503, api.CodeDeployFailed,
		"Deployment artifact unavailable",
		fmt.Sprintf("the live deployment artifact %q is missing from platform storage", layer))
	problem.Hint = "Redeploy the app to publish a new immutable runtime artifact."
	problem.Why = "The deployment still referenced content that no longer exists in the platform artifact store."
	problem.Fix = "Run gregale deploy again from the app source or image."

	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	message := problem.Detail
	if cause != nil {
		message += ": " + cause.Error()
	}
	if _, err := e.store.SetDeploymentFailedEx(markCtx, deploymentID, problem.Code, message,
		problem.Hint, problem.Why, problem.Fix, nil); err != nil {
		e.log.Error("wake: mark missing-artifact deployment failed", "deployment", deploymentID, "err", err)
	}
	return problem
}

// bootInput is the immutable bundle of values needed across the
// unlocked window in Wake's Phase 3. Captured under the Phase 2 lock;
// consumed by Phase 3 (vmmd call) and Phase 4 (post-boot commit).
type bootInput struct {
	insID     string
	appID     string
	accountID string
	appType   state.AppType
	depID     string
	initState state.State
	haveSnap  bool
	// managedCache marks a managed Valkey cache's deployment
	// (runsManagedValkey), read from the deployment row already loaded.
	managedCache bool
	// priorCaptureIDs are a managed cache's captures that were live when
	// the wake read its snapshots, before the VM booted: older than the data
	// the VM will hold, so retired once it runs. A capture published later
	// is not in the list and is never retired here.
	priorCaptureIDs []string
	snapID          string // empty when haveSnap is false
	snapVer         string // empty when haveSnap is false
	// snapKey is the canonical StorageBackend key for the mem blob
	// (issue #96, ADR-025 axis 2). Read from the snap row under
	// Phase 2; consumed by Phase 3 to set SnapshotRef.StorageKey.
	// Empty when haveSnap is false.
	snapKey          string
	snapCaptureToken string
	// snapSealedID and snapSealedKey are the snap row's seal
	// (ADR-20261110210000 slice 3d-3); empty for a plaintext snapshot.
	snapSealedID  string
	snapSealedKey string
	// snapMemBytes is the snap row's guest memory length; vmmd matches it
	// against the requested guest memory before restoring a companion.
	snapMemBytes int64
	// nodeID is the chosen compute_node for this wake (issue #97 /
	// ADR-025 axis 3). Captured under the Phase 2 lock alongside
	// the rest of bootInput so the unlocked Phase 3 vmmd call can
	// route through the right per-target client. Read by Phase 4's
	// best-effort-destroy path on error so the destroy hits the
	// same vmmd instance the boot landed on.
	nodeID string
	// identity is captured under the admission lock and returned with the
	// wake result so downstream gateways do not need a deployment lookup.
	identity         api.PlatformIdentity
	spec             AppSpec
	secretDeliveries []state.AppSecretDeliveryCandidate
	secretFence      state.RuntimeAppSecretFence
	configFence      state.RuntimeAppConfigFence
	releaseConfig    *state.DeploymentRuntimeConfig
	runtimeInputs    *state.RuntimeConfigInputs
	snapshotInputs   *state.RuntimeConfigInputs
	// branchCapture (ADR-20261031193635) restores the lineage parent's
	// credential-free capture with an identity reload; snapID is the
	// capture's ID, not a snapshots row.
	branchCapture bool
	// wakeID is the per-wake-attempt correlation handle (gaps analysis
	// 2026-07-23). UUIDv7 minted at Phase 2 under the lock, persisted
	// on the instances row in CreateInstance, and carried across the
	// unlocked Phase 3 window so the slog calls + WakeResult surface
	// the same value. Fresh on every Wake() — the same instance row
	// can carry many wake_ids over its lifetime as the app parks and
	// wakes again.
	wakeID string
	// startedAt is the wake's accept instant (issue #517 / PR-C /
	// ADR-064). Captured at bootInput construction so the
	// boot_started.RequestedAt + boot_completed.StartedAt pair
	// share a stamp; consumed by the wake.boot_completed emit
	// after the vmmd RPC returns. Best-effort — the watchdog's
	// §6.1 anchor uses instances.started_at separately, so this
	// drift is bounded by 1 row read.
	startedAt time.Time
	// preRPC splits schedd's work from the wake's start to startedAt; it
	// rides wake.boot_started and the pre-RPC phases of
	// schedd_wake_rpc_duration_seconds.
	preRPC events.PreRPCTimings

	// ADR-123: trigger / queued_count / concurrency_at_admit
	// snapshot at admit time. Captured at bootInput construction
	// under the Phase 2 lock and consumed by both the BootStarted
	// (Phase 3 entry, engine.go:1987) and BootCompleted (Phase 4
	// commit, engine.go:2269) emits. The values are immutable
	// across the unlocked Phase 3 window so both rows carry the
	// same snapshot — the customer-facing wake timeline joins them
	// on wake_id and sees identical trigger / queued / concurrency
	// values.
	//
	// queued_count and concurrency_at_admit are both sourced from
	// e.ledger.Concurrency(app.ID) (single read, under lock).
	// The two names reflect "what was the per-app concurrency
	// when this wake admitted" — the names map to the two
	// Cloud-Run fields in the user's reference line. WakeGate.
	// InflightWaiters is NOT stamped (see ADR-123 §Decision 2 —
	// the gateway-side count reflects "currently-waiting request
	// count", not "siblings-admitted").
	trigger            string
	queuedCount        int
	concurrencyAtAdmit int
	chosenTier         string
	// coldReason says why a wake cold-booted instead of restoring (one of
	// the ColdReason* values); empty on a restore.
	coldReason string
	// atCapacity (PR-A) is the bool returned by admitGate's
	// wakeAdmit branch — true when the pre-admit ledger reading is
	// maxConc-1 and this admit pushes the post-admit ledger to the
	// plan's per-app MaxConcurrency ceiling. Stamped on the
	// BootStarted emit; BootCompleted intentionally does NOT carry
	// it (admit-time concept, post-RecordRuntime state is stale).
	atCapacity bool
}

// shouldPersistObservedClass prevents a request-serving workload from losing
// its route when the shorter characterization window reports a no-bind
// worker/job before the normal readiness deadline succeeds. Explicit worker
// and job modes retain their characterization contract. Managed functions
// additionally accept only server-shaped refinements.
func shouldPersistObservedClass(appType state.AppType, executionMode string, observed state.WorkloadClass) bool {
	if observed == "" {
		return false
	}
	// Request and service wakes have already passed the server readiness
	// probe when this code runs. A worker/job report can only mean the
	// shorter characterization window expired before the listener appeared;
	// persisting it would turn a successful slow HTTP boot into a permanent
	// public-routing failure on the next request.
	if executionMode == api.ExecutionModeRequest || executionMode == api.ExecutionModeService {
		switch observed {
		case state.WorkloadClassWorker, state.WorkloadClassJob:
			return false
		}
	}
	// vmmd lets a push-bound worker boot with its private delivery listener
	// bound. That listener is not a public server, so the worker keeps its
	// declared class rather than gaining HTTP routing.
	if executionMode == api.ExecutionModeWorker && observed == state.WorkloadClassHTTP {
		return false
	}
	if appType != state.AppTypeFunction {
		return true
	}
	switch observed {
	case state.WorkloadClassHTTP, state.WorkloadClassGraphQL, state.WorkloadClassGRPC:
		return true
	default:
		return false
	}
}

// timedDestroy issues a vmm.Destroy bounded by `timeout` and the
// caller's ctx. The parent ctx is preserved so cancellation propagates
// normally — if the caller (Wake / Prime / Park / KillStuck) is
// shutting down, the destroy returns immediately rather than
// continuing against a cancelled parent. The timeout is the upper
// bound: a wedged Firecracker can't pin the caller past `timeout`.
//
// nodeID is the compute_node the instance lives on; the router
// forwards to the right per-target vmmd connection. Park / Evict /
// KillStuck read ins.NodeID from the locked row before calling; an
// empty nodeID is treated as "default-local" so legacy test
// fixtures that pre-date PR #113 still work.
//
// KillStuck uses a tighter 5s so a wedged Firecracker can't pin the
// watchdog goroutine. All other callers use DestroyTimeout.
//
// If a destroy really must run after the caller's ctx is cancelled
// (rare — today, none of the callers do this), route it through a
// dedicated cleanup goroutine in cmd/schedd instead of lying about
// the context here.
func (e *Engine) timedDestroy(ctx context.Context, nodeID, instanceID string, timeout time.Duration) error {
	fields, _ := wire.FromContext(ctx)
	if fields.AppID == "" || fields.WakeID == "" {
		if ins, err := e.store.InstanceByID(ctx, instanceID); err == nil {
			if fields.AppID == "" {
				fields.AppID = ins.AppID
			}
			if fields.WakeID == "" {
				fields.WakeID = ins.WakeID
			}
			ctx = wire.WithContext(ctx, fields)
		}
	}
	destroyCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return e.vmm.Destroy(destroyCtx, e.nodeForRoute(nodeID), instanceID)
}

// nodeForRoute returns the node ID the router should dial. Empty
// nodeID (legacy test seam) falls back to the engine's
// defaultLocalNodeID so the single-box path stays routable even
// when callers haven't threaded the placement decision through.
// Production callers always pass a non-empty nodeID (Wake / Prime
// via ChoosePlacement; Park / Evict / snapshotAndPark via
// ins.NodeID).
func (e *Engine) nodeForRoute(nodeID string) string {
	if nodeID != "" {
		return nodeID
	}
	return e.defaultLocalNodeID
}

// bestEffortDestroy is the no-error-discard wrapper around
// timedDestroy at the standard DestroyTimeout, used by Phase 4 /
// Prime error paths where the destroy failure is observation-only
// and the row is already doomed.
func (e *Engine) bestEffortDestroy(ctx context.Context, nodeID, instanceID string) {
	_ = e.timedDestroy(ctx, nodeID, instanceID, DestroyTimeout)
}

// cleanupFailedMirrorAdmission tears down a shadow VM when admission fails
// after its instance row has been created. The gateway may already have hit
// its short dispatch deadline, so destroy and terminal-state writes use a
// detached context with room for both bounded operations.
func (e *Engine) cleanupFailedMirrorAdmission(ctx context.Context, input bootInput) (context.Context, context.CancelFunc) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*DestroyTimeout)
	if err := e.timedDestroy(cleanupCtx, input.nodeID, input.insID, DestroyTimeout); err != nil {
		e.log.Error("mirror: destroy instance after failed admission", "app_id", logsanitize.Field(input.appID),
			"instance_id", input.insID, "wake_id", logsanitize.Field(input.wakeID), "err", err)
	}
	return cleanupCtx, cancel
}

// applyLiveCapacityMB returns the chooser's per-node used_mb input:
// max(live report, ledger.AdmissionUsedMB) when the report is fresh, 0 (sentinel)
// when stale or absent. The ledger floor closes the stale-low /
// hostile-report gap — a vmmd that under-reports its cgroup
// memory.current cannot shrink the live accounting and force schedd
// to over-admit. ADR-025 axis 5 / Tier A1.
//
// Zero is a sentinel: the caller distinguishes "no live report" from
// "report says 0 used" by re-reading the store. The caller logs the
// store error and treats a single missing node as zero headroom so a
// transient store failure on one node doesn't block placement on
// others.
//
// nil receiver is tolerated — a pre-axis-5 fixture's nil capacityTable
// returns 0, the caller falls through to the store, and the legacy
// single-box behaviour is preserved.
func (e *Engine) applyLiveCapacityMB(_ context.Context, nodeID string) int64 {
	if e == nil || e.capacityTable == nil {
		return 0
	}
	now := time.Now
	if e.now != nil {
		now = e.now
	}
	live, ok := e.capacityTable.Lookup(nodeID, now())
	if !ok {
		return 0
	}
	used := int64(live.UsedMB)
	if ledger := int64(e.ledger.AdmissionUsedMB(nodeID)); ledger > used {
		used = ledger
	}
	if used < 0 {
		return 0
	}
	return used
}

// fallbackNodeUsage resolves store-backed usage for a set of nodes with one
// aggregate query and a short-lived cache. The per-node method remains as a
// compatibility fallback for custom Store implementations that predate the
// optional ComputeNodeUsageBatcher interface.
func (e *Engine) fallbackNodeUsage(ctx context.Context, nodes []state.ComputeNode) map[string]int64 {
	used := make(map[string]int64, len(nodes))
	if len(nodes) == 0 {
		return used
	}
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	now := time.Now()
	if e.now != nil {
		now = e.now()
	}
	if cached, ok := e.usageCache.Lookup(ids, now); ok {
		return cached
	}
	if batcher, ok := e.store.(state.ComputeNodeUsageBatcher); ok {
		bulk, err := batcher.ComputeNodeUsedMBByNode(ctx, ids)
		if err == nil {
			e.usageCache.Replace(ids, bulk, now)
			for _, id := range ids {
				used[id] = bulk[id]
			}
			return used
		}
		e.log.Warn("sched: placement: bulk compute node used_mb read failed", "err", err)
	}
	// Compatibility path only: production PgStore and the built-in MemStore
	// both implement the bulk interface above.
	for _, node := range nodes {
		value, err := e.store.ComputeNodeUsedMB(ctx, node.ID)
		if err != nil {
			e.log.Warn("sched: placement: compute node used_mb read failed",
				"node_id", node.ID, "node_name", node.Name, "err", err)
			continue
		}
		used[node.ID] = value
	}
	return used
}

// clockNow is the engine's clock: e.now when a test set it, else time.Now.
func (e *Engine) clockNow() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// nodeUsageForNodes merges fresh vmmd reports with the one-batch store
// fallback. All callers that make a fleet-wide placement decision use this
// helper so a new placement feature cannot accidentally reintroduce an N+1
// ComputeNodeUsedMB loop.
func (e *Engine) nodeUsageForNodes(ctx context.Context, nodes []state.ComputeNode) map[string]int64 {
	used := make(map[string]int64, len(nodes))
	missing := make([]state.ComputeNode, 0, len(nodes))
	for _, node := range nodes {
		if live := e.applyLiveCapacityMB(ctx, node.ID); live > 0 {
			used[node.ID] = live
		} else {
			missing = append(missing, node)
		}
	}
	fallback := e.fallbackNodeUsage(ctx, missing)
	for _, node := range missing {
		used[node.ID] = e.unreportedNodeUsedMB(node, fallback[node.ID])
	}
	return used
}

// unreportedNodeUsedMB is placement's used_mb for a node without a fresh vmmd
// report: a peer node, whose stream reaches only its own scheduler, or this
// node during a stream gap. With a measured basis in the ledger (this node's
// held measurement or the peer's published report, ADR 20261101091815) it is
// the figure Admit uses, but never below what the node's bookings, every
// owner's (bookedMB, frozen excluded), leave under the durable guard's
// overcommit cap; otherwise it is the bookings, as before.
func (e *Engine) unreportedNodeUsedMB(node state.ComputeNode, bookedMB int64) int64 {
	if _, ok := e.ledger.MeasuredAsOf(node.ID); !ok || node.AdmissionCeilingMB <= 0 {
		return bookedMB
	}
	overcommit := int64(node.AdmissionCeilingMB) * int64(api.MeasuredAdmissionMaxOvercommitPercent-100) / 100
	return max(int64(e.ledger.AdmissionUsedMB(node.ID)), bookedMB-overcommit)
}

// nodeCPUUsageForNodes merges the durable fleet-wide instance aggregate with
// this schedd's in-flight ledger. The database view is required because each
// app-owner schedd has its own ledger and may place an instance on a peer
// node; a local-only sum would miss reservations created by another owner.
func (e *Engine) nodeCPUUsageForNodes(ctx context.Context, nodes []state.ComputeNode) map[string]int64 {
	used := make(map[string]int64, len(nodes))
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
		used[node.ID] = int64(e.ledger.UsedCPUMillicoresForNode(node.ID))
	}
	batcher, ok := e.store.(state.ComputeNodeCPUUsageBatcher)
	if !ok || len(ids) == 0 {
		return used
	}
	now := e.clockNow()
	bulk, cached := e.cpuUsageCache.Lookup(ids, now)
	if !cached {
		var err error
		bulk, err = batcher.ComputeNodeUsedCPUMillicoresByNode(ctx, ids)
		if err != nil {
			e.log.Warn("sched: placement: bulk compute node used_cpu_millicores read failed", "err", err)
			return used
		}
		e.cpuUsageCache.Replace(ids, bulk, now)
	}
	for _, id := range ids {
		if bulk[id] > used[id] {
			used[id] = bulk[id]
		}
	}
	return used
}

// nodeVCPUUsageForNodes is the store's fleet-wide guest vCPU booking per
// node, for the same reason as nodeCPUUsageForNodes: another owner's
// instances on a shared node are not in this schedd's ledger. A store without
// the aggregate, or a failed read, leaves placement on the ledger alone.
func (e *Engine) nodeVCPUUsageForNodes(ctx context.Context, nodes []state.ComputeNode) map[string]int64 {
	batcher, ok := e.store.(state.ComputeNodeVCPUUsageBatcher)
	if !ok || len(nodes) == 0 {
		return nil
	}
	ids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		ids = append(ids, node.ID)
	}
	now := e.clockNow()
	if cached, ok := e.vcpuUsageCache.Lookup(ids, now); ok {
		return cached
	}
	used, err := batcher.ComputeNodeUsedVCPUByNode(ctx, ids)
	if err != nil {
		e.log.Warn("sched: placement: bulk compute node used_vcpu read failed", "err", err)
		return nil
	}
	e.vcpuUsageCache.Replace(ids, used, now)
	return used
}

// choosePlacement picks a compute_node for the next wake using the
// pure ChoosePlacement chooser (placement.go). It loads the live
// fleet from the store and the per-node used_mb aggregate, both
// inside the per-app lock so a concurrent wake for the same app
// sees a coherent view. Returns the placement (with TargetURL so
// the wake loop doesn't need a second lookup) or a *api.Problem
// from the chooser when no node has headroom.
//
// Tier A1: the per-node used_mb input now starts from
// applyLiveCapacityMB (live publisher report, ledger floor). When
// the live table has no fresh entry for a node, the chooser falls
// back to the legacy store sum so a silent vmmd degrades to the
// pre-axis-5 behaviour rather than dropping the node from the
// fleet view entirely.
func effectiveAppCPUMillicores(app state.App) int {
	if app.CPUMillicores > 0 {
		return app.CPUMillicores
	}
	return api.DefaultAppCPUMillicores
}

type placementSnapshot struct {
	nodes             []state.ComputeNode
	usedMB            map[string]int64
	usedVCPU          map[string]int64
	usedCPUMillicores map[string]int64
	// preferred is nodes less those whose vmmd is restarting under a
	// notice, when that leaves any (vmmd restart adoption ADR §3).
	preferred []state.ComputeNode
	// cpu counts what the CPU budgets would have refused
	// (ADR-20261109172421).
	cpu *cpuAdmission
}

// choose places r. CPU decides where, never whether (ADR-20261109172421):
// the first pass prefers a node within its vCPU and CPU budgets, and a
// refusal for those alone is retried without them, so a node with memory
// room is chosen and the refusal is only counted.
func (s placementSnapshot) choose(r Request) (Placement, error) {
	p, err := s.chooseOnce(r)
	if err == nil || !refusedForCPU(err) {
		return p, err
	}
	r.ignoreCPUBudgets = true
	if p, err = s.chooseOnce(r); err != nil {
		return p, err
	}
	s.cpu.refusedAt(CPUGatePlacement)
	return p, nil
}

// refusedForCPU reports whether a placement refusal names the vCPU or CPU
// budget.
func refusedForCPU(err error) bool {
	for _, b := range admissionBlockers(err) {
		if b.Code == "node_vcpu" || b.Code == "node_cpu" {
			return true
		}
	}
	return false
}

func (s placementSnapshot) chooseOnce(r Request) (Placement, error) {
	if len(s.preferred) > 0 {
		if p, err := choosePlacementWithCPU(s.preferred, s.usedMB, s.usedVCPU, s.usedCPUMillicores, r); err == nil {
			return p, nil
		}
	}
	return choosePlacementWithCPU(s.nodes, s.usedMB, s.usedVCPU, s.usedCPUMillicores, r)
}

func (e *Engine) loadPlacementSnapshot(ctx context.Context, r Request) (placementSnapshot, error) {
	snapshot, err, ok := prefetchedPlacement(ctx, r)
	if !ok {
		snapshot, err = e.loadPlacementSnapshotFresh(ctx, r)
	}
	if err != nil {
		return snapshot, err
	}
	// ADR-20261024225612: a restore may only land on a node whose CPU can
	// carry the snapshot's recorded CPU state, prefetched or not.
	return snapshot.restorableFor(r), nil
}

func (e *Engine) loadPlacementSnapshotFresh(ctx context.Context, r Request) (placementSnapshot, error) {
	// Phase 2 / Gate A: authorize the app against this schedd's owner and
	// prefer that node for locality. Capacity remains fleet-wide: a saturated
	// owner may spill to a peer through the routed VMM. An empty ownerNodeID
	// preserves the legacy behavior (pick any active node).
	if e.ownerNodeID != "" {
		// Defence-in-depth: refuse to admit if the app's
		// persisted owner doesn't match. The gRPC handler's
		// authorizeApp guard is the load-bearing check (the
		// gateway partitions by apps.node_id before dialling);
		// this is the second-line filter for direct Engine
		// calls (the engine_test.go wake-locality tests).
		app, err := state.App{}, error(nil)
		if r.ownerApp != nil && r.ownerApp.ID == r.AppID {
			app = *r.ownerApp
		} else {
			app, err = e.store.AppByID(ctx, r.AppID)
		}
		if err == nil && app.NodeID != "" && app.NodeID != e.ownerNodeID {
			return placementSnapshot{}, api.ErrCapacity(fmt.Sprintf(
				"placement: app %s is owned by node %s; this schedd owns %s",
				r.AppID, app.NodeID, e.ownerNodeID))
		}
		// Deployment smoke must restore the freshly captured snapshot before
		// promotion. Its producer may differ from the app's owner (prime uses
		// fleet-wide placement), and replacing that locality hint forces a
		// large remote blob fetch on the first public probe. Keep owner affinity
		// for ordinary wakes and for smokes with no usable locality hint.
		if !r.PrioritizeSnapshotLocality || (r.PreferredNodeID == "" && len(r.PreferredNodeIDs) == 0) {
			r.PreferredNodeID = e.ownerNodeID
		}
	}
	var nodes []state.ComputeNode
	var err error
	if e.nodeRegistry != nil && !freshNodePlacement(ctx) {
		nodes = e.nodeRegistry.Snapshot()
	} else {
		nodes, err = e.store.ActiveComputeNodes(ctx)
		if err != nil {
			return placementSnapshot{}, fmt.Errorf("sched: placement: list active compute_nodes: %w", err)
		}
	}
	if r.Kind == KindAgentRun {
		// ADR-20261027090014 §2: agent runs are admitted only on the agent pool.
		nodes = agentPoolNodes(nodes, r.agentPool)
		if r.basePool != nil {
			nodes = agentPoolNodes(nodes, r.basePool)
		}
	}
	// ADR-20261029085904: a node this scheduler's boots keep failing on is
	// placed like a degraded one.
	nodes = e.markUnprovenNodes(nodes)
	if isServiceReplicaPlacementSpread(ctx) {
		capacity, err := e.store.ServiceCapacityPlacement(ctx)
		if err != nil {
			return placementSnapshot{}, fmt.Errorf("sched: placement: read service recovery slots: %w", err)
		}
		if capacity.Enabled {
			eligible := make([]state.ComputeNode, 0, len(nodes))
			for _, node := range nodes {
				if slots, healthy := capacity.Nodes[node.ID]; healthy && slots.Used < slots.Slots {
					eligible = append(eligible, node)
				}
			}
			nodes = eligible
		}
	}
	// One pass over the fleet — use fresh vmmd capacity where available, and
	// resolve all misses through one bulk store aggregate (Tier A1). The
	// memory, CPU and vCPU aggregates are independent reads (ADR-1741).
	var usedMB, usedCPUMillicores, fleetVCPU map[string]int64
	concurrently(
		func() { usedMB = e.nodeUsageForNodes(ctx, nodes) },
		func() { usedCPUMillicores = e.nodeCPUUsageForNodes(ctx, nodes) },
		func() { fleetVCPU = e.nodeVCPUUsageForNodes(ctx, nodes) },
	)
	usedVCPU := make(map[string]int64, len(nodes))
	for _, n := range nodes {
		// Tier A2: the chooser enforces compute_nodes.vcpu_budget per node
		// against the larger of this ledger's booking and the store's
		// fleet-wide one, which also counts other owners' instances on a
		// shared node; absent or zero is treated as 0 by the chooser.
		usedVCPU[n.ID] = int64(e.ledger.EffectiveFleetVCPUForNode(n.ID, fleetVCPU[n.ID], n.VCPUBudget))
		// ADR-1151: under quiet pause admission both CPU gates count only
		// active instances, as Admit does; without it these are bookings.
		usedCPUMillicores[n.ID] = e.ledger.EffectiveCPUMillicoresForNode(n.ID, usedCPUMillicores[n.ID], cpuBudgetMillicores(n))
	}
	snapshot := placementSnapshot{
		nodes: nodes, usedMB: usedMB, usedVCPU: usedVCPU,
		usedCPUMillicores: usedCPUMillicores, cpu: e.ledger.cpuAdmission,
	}
	if preferred, ok := preferUnnoticed(ctx, e.restartNotices, nodes); ok {
		snapshot.preferred = preferred
	}
	return snapshot, nil
}

func (e *Engine) choosePlacementLocked(ctx context.Context, r Request) (Placement, error) {
	snapshot, err := e.loadPlacementSnapshot(ctx, r)
	if err != nil {
		return Placement{}, err
	}
	if charge, headroom, ok := e.ledger.SandboxPlacementTerms(r); ok {
		r.placementChargeMB, r.placementHeadroomPercent = charge, headroom
	}
	return snapshot.choose(e.withAppInstances(r))
}

// spreadsReplicas reports whether an admission keeps away from the app's other
// instances (ADR-20261026140000): service replicas, whose desired count is a
// failure-isolation contract, and minimum-instance floors, which keep capacity
// warm. A cold burst keeps its snapshot locality instead, because a local
// restore takes well under a second and a remote one many seconds.
func spreadsReplicas(ctx context.Context, trigger string) bool {
	switch trigger {
	case TriggerServiceReplica, TriggerFloor, TriggerFloorDep:
		return true
	}
	return isServiceReplicaPlacementSpread(ctx)
}

// withAppInstances supplies a spreading request with the app's live instances
// per node.
func (e *Engine) withAppInstances(r Request) Request {
	if r.SpreadReplicas && r.AppInstancesByNode == nil && e.ledger != nil {
		r.AppInstancesByNode = e.ledger.AppInstancesByNode(r.AppID)
	}
	return r
}

// chooseRestorePlacementLocked counts restore pressure, selects a fitting
// node, and reserves one in-flight slot before another restore on this engine
// may make a placement decision. When the store keeps shared leases, the
// other schedds' in-flight restores are read without a lock and this engine's
// lease lasts through the vmmd RPC (ADR 20261103195512); local counts alone
// remain the fallback if the store is temporarily unavailable.
func (e *Engine) chooseRestorePlacementLocked(ctx context.Context, r Request) (Placement, func(), error) {
	r.restorePressureAware = !r.PrioritizeSnapshotLocality
	r = e.withAppInstances(r)
	snapshot, err := e.loadPlacementSnapshot(ctx, r)
	if err != nil {
		return Placement{}, nil, err
	}

	leases, shared := e.store.(state.SnapshotRestorePressureLeases)
	var sharedCounts map[string]int
	if shared {
		e.restorePlacementMu.Lock()
		own := make([]string, 0, len(e.restorePlacementLeases))
		for leaseID := range e.restorePlacementLeases {
			own = append(own, leaseID)
		}
		e.restorePlacementMu.Unlock()
		countCtx, cancel := context.WithTimeout(ctx, restorePressureCoordinationTimeout)
		sharedCounts, err = leases.ActiveSnapshotRestoreCounts(countCtx, own)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return Placement{}, nil, ctx.Err()
			}
			e.warnRestorePressureFallback("read shared counts", err)
			shared = false
		}
	}

	e.restorePlacementMu.Lock()
	pressure := make(map[string]int, len(sharedCounts)+len(e.restorePlacementInFlight))
	for nodeID, inFlight := range sharedCounts {
		pressure[nodeID] = inFlight
	}
	for nodeID, inFlight := range e.restorePlacementInFlight {
		pressure[nodeID] += inFlight
	}
	r.restorePressureByNode = pressure
	placement, err := snapshot.choose(r)
	if err != nil {
		e.restorePlacementMu.Unlock()
		return Placement{}, nil, err
	}
	leaseID := ""
	if shared {
		leaseID = uuid.NewString()
	}
	localRelease := e.reserveLocalRestorePlacementLocked(placement.NodeID, leaseID)
	e.restorePlacementMu.Unlock()
	if !shared {
		return placement, localRelease, nil
	}
	sharedRelease, err := leases.ReserveSnapshotRestore(ctx, leaseID, placement.NodeID, restorePressureLeaseTTL)
	if err != nil {
		if ctx.Err() != nil {
			localRelease()
			return Placement{}, nil, ctx.Err()
		}
		e.warnRestorePressureFallback("reserve shared lease", err)
		return placement, localRelease, nil
	}
	return placement, combineRestorePressureReleases(sharedRelease, localRelease), nil
}

// The vmmd restore RPC is bounded by WakingTimeout (6s); this lease allows
// process and RPC cleanup time before a crashed schedd's reservation expires.
const restorePressureLeaseTTL = 30 * time.Second

// Bounds the shared count read. A brief store hiccup falls back to local
// accounting instead of delaying the wake.
const restorePressureCoordinationTimeout = 250 * time.Millisecond

func (e *Engine) reserveLocalRestorePlacementLocked(nodeID, leaseID string) func() {
	if e.restorePlacementInFlight == nil {
		e.restorePlacementInFlight = make(map[string]int)
	}
	e.restorePlacementInFlight[nodeID]++
	if leaseID != "" {
		if e.restorePlacementLeases == nil {
			e.restorePlacementLeases = make(map[string]struct{})
		}
		e.restorePlacementLeases[leaseID] = struct{}{}
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			e.restorePlacementMu.Lock()
			defer e.restorePlacementMu.Unlock()
			if inFlight := e.restorePlacementInFlight[nodeID]; inFlight > 1 {
				e.restorePlacementInFlight[nodeID] = inFlight - 1
			} else {
				delete(e.restorePlacementInFlight, nodeID)
			}
			if leaseID != "" {
				delete(e.restorePlacementLeases, leaseID)
			}
		})
	}
	return release
}

func combineRestorePressureReleases(releases ...func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, release := range releases {
				if release != nil {
					release()
				}
			}
		})
	}
}

func (e *Engine) warnRestorePressureFallback(operation string, err error) {
	if e.log != nil {
		e.log.Warn("sched: shared snapshot restore pressure unavailable; using local counts", "operation", operation, "err", err)
	}
}

// ClaimUnplaced is the schedd-side async placement claim
// (Phase 2 / Gate A migration 00091 — apps.node_id nullable).
//
// Called by pkg/sched.PlacementClaimSubscriber when apid emits a
// NotifyAppChanged "created" event. The post-00091 schema lets
// apid insert with node_id = NULL; every schedd races to stamp
// the owner via Store.SetAppNodeID, whose conditional UPDATE
// serialises N schedds into exactly one winner.
//
// Idempotent: a redelivered notify or a peer that already won
// both observe app.NodeID != "" and return nil. Returns the
// underlying store / chooser error wrapped with %w+op when
// placement cannot proceed (capacity exhausted, FK rejection,
// etc.); the caller logs and continues. Only kind=created triggers a
// claim, so a later update is not a retry: the next unplaced sweep
// (about a minute later) is.
//
// Caller contract:
//   - ctx must be cancellable; the subscriber drops on cancel.
//   - The unplaced sweep (Engine.SweepUnplaced) calls this for each
//     ListUnplacedApps row at boot and then about once a minute
//     (closes the pg_notify missed-event window).
func (e *Engine) ClaimUnplaced(ctx context.Context, appID string) error {
	if appID == "" {
		return fmt.Errorf("sched: claim unplaced: empty app id")
	}
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		// AppByID wraps state.ErrNotFound for a deleted row; the
		// subscriber drops silently on that path (M7 hard-delete
		// is expected; re-stamping a deleted app is a bug).
		return fmt.Errorf("sched: claim unplaced: lookup app: %w", err)
	}
	if app.NodeID != "" {
		// Already claimed (by us on redelivery or by a peer).
		// Idempotent no-op.
		return nil
	}
	if app.RAMMB <= 0 {
		// Defensive: the quota path normally guarantees a positive
		// RAM. A non-positive value would have choosePlacementLocked
		// return ErrCapacity before SetAppNodeID ever runs — which
		// means the row stays NULL and another peer would also see
		// it. Better to drop loudly here than to spin on a bad row.
		e.log.Warn("sched: claim unplaced: skipping app with non-positive RAM",
			"app_id", appID, "ram_mb", app.RAMMB)
		return nil
	}
	if _, err := state.AppResourceAccount(ctx, e.store, app); err != nil {
		return fmt.Errorf("sched: claim unplaced: lookup account: %w", err)
	}
	placement, ok := e.chooseOwnerByLoad(ctx, app)
	if !ok {
		placement, err = e.choosePlacementLocked(ctx, Request{
			AppID:          appID,
			RAMMB:          app.RAMMB,
			VCPU:           appVCPUs(app),
			CPUMillicores:  appCPUBookingMillicores(app),
			MaxConcurrency: app.MaxConcurrency,
		})
		if err != nil {
			return fmt.Errorf("sched: claim unplaced: choose: %w", err)
		}
	}
	if err := e.store.SetAppNodeID(ctx, appID, placement.NodeID); err != nil {
		if errors.Is(err, state.ErrConflict) {
			// Peer won between our AppByID and SetAppNodeID.
			// Expected under contention; drop silently.
			return nil
		}
		return fmt.Errorf("sched: claim unplaced: stamp owner: %w", err)
	}
	// Re-emit so any listener interested in the binding (the
	// gateway's schedd client cache rebuild, the runbook's
	// SELECT … GROUP BY node_id observability) sees the
	// transition. The subscriber itself filters out kind=claimed
	// to avoid re-entry.
	if e.notif != nil {
		payload := string(safetext.JSONObject(appPlacementChange{
			Kind: "claimed", AppID: appID, NodeID: placement.NodeID,
		}))
		if err := e.notif.Notify(ctx, db.NotifyAppChanged, payload); err != nil {
			e.log.Warn("sched: claim unplaced: notify claimed",
				"app_id", appID, "node_id", placement.NodeID, "err", err)
		}
	}
	e.log.Info("sched: claim unplaced: stamped owner",
		"app_id", appID, "node_id", placement.NodeID, "node_name", placement.Name)
	return nil
}

// RebalancePressuredApps (Tier A9 / ADR-087) reassigns a
// single pressured app to a peer schedd's fleet when the
// owner-of-record is at sustained capacity-refusal pressure.
// The cheap path (this method) only handles the parked-only
// case; the policy-gated live-instance migration hook was
// removed in the Tier A10 follow-up PR (see the comment at the
// ReassignAppOwner call site below) — peer-to-peer live
// migration on the pressure path is a Tier A10.1 follow-up
// pending a real peer-to-peer migrator (ADR-066's four-phase
// handoff only supports destination = local schedd).
//
// Triggered by the pressure-rebalancer (pkg/sched/pressure_rebalancer.go)
// on every sweep where the app's sliding-window AtCapacity
// count exceeds the threshold. The watcher increments the
// consecutive-sweep counter BEFORE this call; the policy gate
// (migrate_after_2) reads the counter to decide whether to
// also fire the four-phase live handoff.
//
// appID is the pressured app. Empty string means "cold-start
// sweep" — every app currently above the threshold is in
// scope (the watcher enumerates via aggregator.PressuredApps).
//
// Errors are logged per-app; the batch returns nil on
// non-conflict failures (a transient DB blip on one app must
// not halt the sweep — the next sweep retries).
func (e *Engine) RebalancePressuredApps(ctx context.Context, appID string) error {
	if e.ownerNodeID == "" {
		// Legacy single-box posture: no peer to migrate to.
		// The pressure signal is informative only; the
		// threshold is the operator's cue to add capacity.
		return nil
	}
	return e.rebalancePressured(ctx, appID, e.ownerNodeID)
}

// rebalancePressured moves the parked app appID off fromNodeID, its owner,
// to a peer with headroom. The owner's schedd calls it for itself; under
// control-plane owner authority (ADR-20261110210000 §4) the control plane
// calls it for a node's release request.
func (e *Engine) rebalancePressured(ctx context.Context, appID, fromNodeID string) error {
	if appID == "" {
		// Cold-start sweep is delegated to the watcher; the
		// engine's per-app method is the per-tick path.
		return nil
	}

	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return fmt.Errorf("sched: pressure rebalance: lookup app: %w", err)
	}
	// apps.node_id is the source of truth for ownership. If a
	// peer schedd already claimed the app (a racing sweep
	// won), or the app is no longer ours, silently drop.
	if app.NodeID == "" {
		e.observePressure("no_eligibility")
		return nil
	}
	if app.NodeID != fromNodeID {
		e.observePressure("no_eligibility")
		return nil
	}
	// Eligibility filter — mirrors RebalanceOrphanedApps.
	if app.Status != state.AppActive && app.Status != state.AppEvictedCold {
		e.observePressure("no_eligibility")
		return nil
	}
	// Cooldown filter — apps.reassigned_at is the authoritative
	// source. The pressure-rebalancer's per-apps cooldown is the
	// same deadline as the dead-node rebalancer's; both stamp
	// the same column via Store.ReassignAppOwner.
	cooldownSec := api.RebalanceCooldownSeconds
	if e.rebalanceCooldownSeconds > 0 {
		cooldownSec = e.rebalanceCooldownSeconds
	}
	if app.ReassignedAt != nil &&
		time.Since(*app.ReassignedAt) < time.Duration(cooldownSec)*time.Second {
		e.observePressure("cooldown")
		return nil
	}
	// ADR-087's cheap path reassigns parked-only apps, and peer-to-peer
	// live migration is not implemented (see the hook note below), so an
	// app with resident instances stays pinned. Re-homing it anyway left
	// those instances outside the new owner's admission ledger: on
	// production-us the new owner admitted max_concurrency more on the
	// peer, cold-booting them, while the old owner's instance still ran
	// (hunt #9, H9-101: 3 running against max_concurrency 2).
	if live, err := e.appHasResidentInstances(ctx, app.ID); err != nil {
		return fmt.Errorf("sched: pressure rebalance: list instances: %w", err)
	} else if live {
		e.observePressure("no_eligibility")
		return nil
	}
	// Peer selection — name-ASC sort, deterministic.
	// Tier A10 / ADR-088: per-app overflow_node preference. If
	// the customer pinned a spill target, try it first; on
	// miss (inactive / no headroom / gone) the engine observes
	// `overflow_target_unavailable` on the A9 outcome axis
	// AND `unavailable` on the A10 spill axis, then falls
	// through to the existing first-peer-with-headroom path.
	// A successful overflow-target assignment is counted as a
	// regular `migrated` on the A9 axis (the outcome is the
	// same — the app moved) and `used` on the A10 axis (the
	// preference was honoured). The two metric surfaces stay
	// independent so a Grafana panel can branch "did the
	// preference matter?" without reading the same series.
	var overflowTargetUsed bool
	peer := ""
	if app.OverflowNode != nil && *app.OverflowNode != "" {
		var perr error
		peer, perr = e.findOverflowPeerWithHeadroom(ctx, app, *app.OverflowNode)
		if perr != nil {
			e.log.Warn("sched: pressure rebalance: overflow peer lookup",
				"app_id", app.ID, "overflow_node", *app.OverflowNode, "err", perr)
		}
		if peer != "" {
			overflowTargetUsed = true
		} else {
			// Mirror the unavailable outcome on the A9 axis so
			// the dashboard's existing "no_headroom" panel
			// doesn't swallow a preference miss as a routine
			// "fleet full" event. Operators branching on
			// `overflow_target_unavailable` know the customer
			// pinned a target and the engine couldn't honour
			// it (vs `no_headroom` which is "no peer anywhere
			// on the fleet has space").
			e.observePressure("overflow_target_unavailable")
			e.observeOverflowSpill("unavailable")
		}
	}
	if peer == "" {
		peer, err = e.findPeerWithHeadroom(ctx, app)
		if err != nil {
			return fmt.Errorf("sched: pressure rebalance: find peer: %w", err)
		}
		if peer == "" {
			e.observePressure("no_headroom")
			// Tier A10 / ADR-088: if the customer's
			// overflow_node preference was missed earlier
			// (overflowTargetUsed=false) and the fallback
			// also produced no peer, no spill-axis label is
			// warranted — the sweep simply had no place to
			// land the app. A non-empty peer would have
			// bumped `fallback_used` at the success site.
			return nil
		}
		// Tier A10 / ADR-088: the overflow preference was
		// missed earlier (overflowTargetUsed=false) and
		// the A9 fallback actually landed a peer. Bump
		// `fallback_used` so the spill-axis panel
		// distinguishes "preference lost, fleet empty"
		// (no fallback_used increment) from "preference
		// lost, fleet absorbed the app" (this increment).
		if !overflowTargetUsed {
			e.observeOverflowSpill("fallback_used")
		}
	}
	// Live-instance migration hook (Tier A10 follow-up):
	// previously called e.maybeMigrateLiveInstancesFor here and
	// bumped observePressure("peer_live_migrated") on success.
	// That helper always no-op'd because MigrateLiveInstances
	// self-skips when deadNodeID == e.ownerNodeID (engine.go:2944
	// in pkg/sched/engine.go), and ADR-066's four-phase handoff
	// only supports destination = local schedd (active-passive HA,
	// ADR-083) — peer-to-peer live migration on the pressure path
	// is a Tier A10.1 follow-up. Until that ships, the pressure
	// rebalancer's effective policy is `skip_live`: only parked
	// apps are reassigned; apps with live instances on the owner
	// stay pinned (the customer's wake fails until the instances
	// drain). The migration policy knob keeps the closed set
	// {skip_live, migrate_after_1, migrate_after_2} so a future
	// PR can wire the policy to a real peer-to-peer migrator
	// without churn on the API surface.
	//
	// Atomic reassign of apps.node_id. RowsAffected==0 (the
	// peer-claim race) is the only conflict path; the engine
	// sees ErrConflict and increments the conflict metric.
	// ADR-20261028200212: the parked-only move re-checks for resident
	// instances under the app row lock admissions take, so a wake that
	// passed its ownership check before the move cannot land an instance
	// after it; the check above is only the cheap early exit.
	reassign := e.store.ReassignAppOwner
	if parked, ok := e.store.(state.ParkedAppOwnerReassigner); ok {
		reassign = parked.ReassignParkedAppOwner
	}
	if err := reassign(ctx, app.ID, app.NodeID, peer); err != nil {
		if errors.Is(err, state.ErrAppResident) {
			e.observePressure("no_eligibility")
			return nil
		}
		if errors.Is(err, state.ErrConflict) {
			e.observePressure("conflict")
			return nil
		}
		e.observePressure("no_eligibility")
		e.log.Warn("sched: pressure rebalance: reassign failed",
			"app_id", app.ID, "from_node", app.NodeID, "to_node", peer, "err", err)
		return nil
	}
	// Reset the aggregator slice for this app — the new owner
	// may be at lower pressure; let the counter rebuild
	// against the new owner's metric.
	if e.pressureAggregator != nil {
		e.pressureAggregator.Reset(app.ID)
	}
	e.ResetPressureSweepCounter(app.ID)
	e.observePressure("migrated")
	// Tier A10 / ADR-088: bump the spill-axis `used` counter
	// alongside the A9 `migrated` outcome. The two metric
	// surfaces stay independent so a Grafana panel can branch
	// "did the preference matter?" (used vs no_used) without
	// reading the same series with two queries.
	if overflowTargetUsed {
		e.observeOverflowSpill("used")
	}
	// Emit the per-app reassignment notify. The gateway's
	// per-node schedd client cache subscribes to this channel
	// and evicts the now-stale dial target for the old owner;
	// pkg/sched/placement_claim.go's subscriber drops the
	// pressure_rebalanced kind so no re-entry loop happens.
	if e.notif != nil {
		payload := string(safetext.JSONObject(appPlacementChange{
			Kind: "pressure_rebalanced", AppID: app.ID, FromNode: app.NodeID, ToNode: peer,
		}))
		if err := e.notif.Notify(ctx, db.NotifyAppChanged, payload); err != nil {
			e.log.Warn("sched: pressure rebalance: notify rebalanced",
				"app_id", app.ID, "from", app.NodeID, "to", peer, "err", err)
		}
	}
	e.log.Info("sched: pressure rebalance: migrated app",
		"app_id", app.ID, "slug", app.Slug,
		"from_node", app.NodeID, "to_node", peer)
	return nil
}

// observePressure is the per-outcome pressure-rebalancer metric
// helper. Centralising the nil-safety keeps the call sites
// single-line.
// appHasResidentInstances reports whether any instance of appID still holds
// resident RAM (state.CountsForRAM), wherever it runs.
func (e *Engine) appHasResidentInstances(ctx context.Context, appID string) (bool, error) {
	instances, err := e.liveInstancesForApp(ctx, appID)
	if err != nil {
		return false, err
	}
	for _, ins := range instances {
		if state.State(ins.State).CountsForRAM() {
			return true, nil
		}
	}
	return false, nil
}

func (e *Engine) observePressure(outcome string) {
	if e.ops != nil {
		e.ops.PressureReassignments(outcome).Inc()
	}
}

// observeOverflowSpill is the per-outcome Tier A10 / ADR-088
// overflow_node preference metric helper. Mirrors
// observePressure's nil-safe shape so the call sites stay
// single-line and the metric surface stays "ops != nil → bump".
func (e *Engine) observeOverflowSpill(outcome string) {
	if e.ops != nil {
		e.ops.OverflowTargetSpillHits(outcome).Inc()
	}
}

// findPeerWithHeadroom returns the first peer (sorted by name
// ASC, deterministic) whose admission_headroom is at least
// app.RAMMB + api.PerVMOverheadMB. Returns "" if no peer
// qualifies. Errors are wrapped with %w+op.
func (e *Engine) findPeerWithHeadroom(ctx context.Context, app state.App) (string, error) {
	var nodes []state.ComputeNode
	if e.nodeRegistry != nil {
		nodes = e.nodeRegistry.Snapshot()
	} else {
		var err error
		nodes, err = e.store.ActiveComputeNodes(ctx)
		if err != nil {
			return "", fmt.Errorf("sched: pressure rebalance: list active nodes: %w", err)
		}
	}
	// Sort by name for deterministic tie-break (the caller
	// picks the first peer with headroom, so the iteration
	// order is load-bearing for the test surface).
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	neededMB := int64(app.RAMMB) + int64(api.PerVMOverheadMB)
	usedByNode := e.nodeUsageForNodes(ctx, nodes)
	for _, n := range nodes {
		// The app's current owner: this node on the owner's own path,
		// the requesting node on the control plane's.
		if n.ID == app.NodeID || n.ID == e.ownerNodeID {
			continue
		}
		used := usedByNode[n.ID]
		ceiling := n.AdmissionCeilingMB
		if ceiling <= 0 {
			ceiling = api.RAMAdmissionCeilingMB
		}
		if int64(ceiling)-used >= neededMB {
			return n.ID, nil
		}
	}
	return "", nil
}

// findOverflowPeerWithHeadroom (Tier A10 / ADR-088) resolves a
// per-app overflow_node preference to a single peer UUID,
// applying the same headroom check findPeerWithHeadroom uses.
// targetUUID is the resolved compute_nodes.id the customer
// pinned at create / PATCH time (apid does the name → UUID
// resolution server-side so this helper never sees a wire
// shape). Returns "" if any of the following is true:
//
//   - targetUUID == e.ownerNodeID (no-op self-migration).
//   - target node is missing (operator deleted it; the FK
//     ON DELETE SET NULL would have cleared the column, but a
//     racing sweep can still observe the prior value before
//     the SET NULL lands).
//   - target node is inactive (operator drained it; the
//     customer didn't notice and never unset the preference).
//   - target node has no headroom for this app
//     (ceiling - used < neededMB).
//
// Errors from the underlying Store reads are wrapped with
// %w+op; the engine caller decides whether to log+fall-through
// (it does) or surface the error (it doesn't — the fallback
// path is the canonical recovery).
func (e *Engine) findOverflowPeerWithHeadroom(ctx context.Context, app state.App, targetUUID string) (string, error) {
	if targetUUID == e.ownerNodeID || targetUUID == app.NodeID {
		return "", nil
	}
	n, err := e.store.ComputeNodeByID(ctx, targetUUID)
	if err != nil {
		// ErrNotFound is the deleted-node path — the FK
		// ON DELETE SET NULL would normally have cleared
		// the column, so this is a racing-sweep observation
		// only. ANY other error is also swallowed (logged at
		// debug below) because the engine's fallback to
		// first-peer-with-headroom is the canonical recovery
		// for a preference miss — a transient store blip
		// shouldn't escalate to a sweep-wide failure. Return
		// "" + nil so the caller falls through without
		// logging at warn.
		if !errors.Is(err, state.ErrNotFound) {
			e.log.Debug("sched: pressure rebalance: overflow peer lookup failed",
				"app_id", app.ID, "overflow_node", targetUUID, "err", err)
		}
		return "", nil
	}
	if !n.Active {
		return "", nil
	}
	used := e.nodeUsageForNodes(ctx, []state.ComputeNode{n})[n.ID]
	ceiling := n.AdmissionCeilingMB
	if ceiling <= 0 {
		ceiling = api.RAMAdmissionCeilingMB
	}
	neededMB := int64(app.RAMMB) + int64(api.PerVMOverheadMB)
	if int64(ceiling)-used < neededMB {
		return "", nil
	}
	return n.ID, nil
}

// pressureSweepCounterValue is the read-only accessor for the
// pressure-sweep counter. Read under the mutex; no allocation
// (the engine's watchdog / engine test paths use the value).
func (e *Engine) pressureSweepCounterValue(appID string) int {
	if e == nil {
		return 0
	}
	e.pressureSweepMu.Lock()
	defer e.pressureSweepMu.Unlock()
	return e.pressureSweepCounter[appID]
}

// nodeAdmissionLimits are one node's per-node admission limits, read
// together so a re-admission costs one node read.
type nodeAdmissionLimits struct {
	ceilingMB, vcpuBudget, cpuBudgetMillicores int
}

// resolveNodeAdmission reads a node's admission ceiling, vCPU budget and
// CPU budget in one store call, for re-admissions that thread the node's
// limits into the ledger reservation — without them, NodeLedger.Admit falls
// back to the global api.RAMAdmissionCeilingMB / api.VCPUSlots and a
// heterogeneous fleet with one smaller node gets over-admitted (violating
// invariant §6.2-2).
//
// An error returns zero limits, which the ledger treats as the legacy
// single-box fallback (safe for an unregistered node or a transient store
// error; slightly less safe but never silently wrong). Called with e.mu NOT
// held; ComputeNodeByID is read-only.
func (e *Engine) resolveNodeAdmission(ctx context.Context, nodeID string) (nodeAdmissionLimits, error) {
	if nodeID == "" {
		return nodeAdmissionLimits{}, nil
	}
	n, err := e.store.ComputeNodeByID(ctx, nodeID)
	if err != nil {
		return nodeAdmissionLimits{}, err
	}
	// One formula for the whole package: see cpuBudgetMillicores, which
	// applies spec §1's CPUOvercommit. A second copy here is how the
	// overcommit factor went missing from the admission path before.
	return nodeAdmissionLimits{ceilingMB: n.AdmissionCeilingMB, vcpuBudget: n.VCPUBudget, cpuBudgetMillicores: int(cpuBudgetMillicores(n))}, nil
}

// resolveNodeCeiling returns (ceilingMB, vcpuBudget) for a nodeID. The
// migration harness takes it as a function value to thread the destination's
// per-node limits into the Phase 3 ledger reservation.
func (e *Engine) resolveNodeCeiling(ctx context.Context, nodeID string) (int, int, error) {
	limits, err := e.resolveNodeAdmission(ctx, nodeID)
	return limits.ceilingMB, limits.vcpuBudget, err
}

// BuildAppSpecForMigration (Tier A5 / ADR-066) rebuilds the
// AppSpec shape vmmd needs to restore a migrated VM from the
// local app + deployment view. The lookup walks: instance → app
// + deployment → drive0 base key + drive1 layer key + sealed
// env (filtered through dep.OverrideEnvSecrets) + api env +
// egress allowlist + override port + override healthcheck path.
//
// This method is the migration path's analogue of the Wake-time
// spec builder (engine.go:911-948). The two MUST stay in lock-
// step — a divergence silently regresses the migration:
//
//   - wrong LayerKey → cold-boot from the base, not the layer
//     (the snapshot the dying vmmd wrote is irrelevant; the
//     guest overlayfs mounts the base as drive1 too)
//   - wrong VCPUCount (e.g. app.MaxConcurrency) → Scale-tier
//     apps under-provisioned post-migration
//   - dropped EgressMbit → no per-plan tc cap on the migrated
//     netns (Scale tier ships at 200 Mbit; a 0 cap removes it)
//   - dropped HealthcheckPath → readiness probe skipped; vmmd
//     falls back to TCP-accept which can pass for an unready
//     app (issue #460 / ADR-053, ADR-057 / PR-D)
//   - swallowed secrets/env errors → guest env.json ships
//     empty; Stripe keys and DB creds silently disappear
//
// Returns an error if the instance / app / deployment triple
// can't be resolved. The caller (MigrationHarness.loadAppSpecForInstance)
// treats this as a Phase 3 setup failure and rolls back
// Phase 2 + Phase 4.
func (e *Engine) BuildAppSpecForMigration(ctx context.Context, instanceID string) (AppSpec, error) {
	spec, _, err := e.buildAppSpecForMigrationWithValues(ctx, instanceID)
	return spec, err
}

func (e *Engine) buildAppSpecForMigrationWithValues(ctx context.Context, instanceID string) (AppSpec, state.RuntimeAppValuesSnapshot, error) {
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: instance by id: %w", err)
	}
	app, err := e.store.AppByID(ctx, ins.AppID)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: app by id: %w", err)
	}
	if run, err := e.rehearsalNetworkRun(ctx, app.ID); err != nil || run != "" {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, errors.New("rehearsal network policy unavailable or migration unsupported")
	}

	if err := e.checkApplicationStandardAdmission(ctx, app); err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, err
	}
	var dep state.Deployment
	if ins.DeploymentID != "" {
		dep, err = e.store.DeploymentByID(ctx, ins.DeploymentID)
		if err != nil {
			return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: instance deployment by id: %w", err)
		}
	} else {
		// Legacy instance rows created before deployment correlation was
		// required retain the previous best-effort live-deployment lookup.
		dep, err = state.ResolveProductionDeployment(ctx, e.store, ins.AppID)
		if err != nil {
			return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: live deployment: %w", err)
		}
	}
	acct, err := state.AppResourceAccount(ctx, e.store, app)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: account by id: %w", err)
	}
	app, err = state.ResolveAppForDeployment(ctx, e.store, app, dep)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: workload settings: %w", err)
	}
	if err := e.checkCapturedApplicationStandardAdmission(ctx, ins.ID, app, acct, dep); err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, err
	}
	limits := api.MustLimitsFor(acct.Plan)
	runtimeValues, err := e.loadRuntimeDeploymentValues(ctx, app, dep)
	runtimeInputs := runtimeValues.Inputs
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: runtime inputs: %w", err)
	}
	migrationInputs := &migrationRuntimeInputs{ExpectedWakeID: ins.WakeID, WakeID: uuid.NewString(), Cold: runtimeInputs}
	if receipts, ok := e.store.(state.RuntimeConfigReceiptStore); ok && ins.DeploymentID != "" {
		captured, exists, err := receipts.InstanceRuntimeConfigReceipt(ctx, ins.ID)
		if err != nil {
			return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: source receipt: %w", err)
		}
		if exists && captured.Scope == normalizedDeploymentScope(dep.Scope) {
			migrationInputs.Restored = &captured
		}
	}
	// Sealed env is filtered through dep.OverrideEnvSecrets
	// (jsonb) when present, mirroring the Wake path at
	// engine.go:907-910. A migration without the override
	// surface ships the full secret set; one with the override
	// ships only the requested env_keys. A missing-required
	// key fails loud (the legacy "stage everything" path is
	// preserved when OverrideEnvSecrets is nil).
	sealedEnv := runtimeValues.MainSecrets
	sidecars, sidecarCandidates, err := e.sidecarsForDeploymentWithValues(ctx, dep, app.AccountID, &runtimeValues.Snapshot)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: sidecars: %w", err)
	}
	secretCandidates, err := mergeSecretDeliveryCandidates(sealedEnv.Candidates, sidecarCandidates)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: sidecar secret versions changed during preparation: %w", err)
	}
	addRuntimeSecretVersions(&migrationInputs.Cold, secretCandidates, sealedEnv.AllSecrets)
	addRuntimeSidecarSecretVersions(&migrationInputs.Cold, sidecarCandidates)
	migrationInputs.Cold.SecretRefs = sealedEnv.References
	if ins.DeploymentID == "" {
		migrationInputs = nil // legacy rows cannot bind input evidence to a deployment
	}
	mainDependencies, err := mainWorkloadDependenciesForDeployment(dep, sidecars)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: primary workload dependencies: %w", err)
	}
	runtimeValues.APIEnv, err = appendEnvironmentGitOpsServiceBindings(runtimeValues.APIEnv, sealedEnv.Entries, dep)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: GitOps service bindings: %w", err)
	}
	privateNetwork := e.privateNetworkProjection(ctx, app)
	healthcheckPath, healthcheckGRPC, healthcheckGRPCService := startupProbeForApp(dep, app)
	pinnedBase, err := e.deploymentBaseKey(ctx, app, dep, layerKey(dep.RootfsKey, dep.ID))
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, err
	}
	pushDelivery, err := e.workerPushDelivery(ctx, app)
	if err != nil {
		return AppSpec{}, state.RuntimeAppValuesSnapshot{}, fmt.Errorf("sched: build app spec: %w", err)
	}
	app = app.WithAPISandboxEgress()
	return AppSpec{
		migrationRuntime:   migrationInputs,
		WakeID:             ins.WakeID,
		BaseKey:            pinnedBase,
		LayerKey:           layerKey(dep.RootfsKey, dep.ID),
		VCPUCount:          int32(appVCPUs(app)),
		CPUWeight:          appCPUWeight(app),
		CPUUncapped:        true,
		MemSizeMiB:         int32(app.RAMMB),
		CPUMillicores:      int32(appCPUMillicores(app)),
		EgressMbit:         int32(limits.EgressMbit),
		RequestConcurrency: vmmRequestConcurrency(app, limits),
		// M-3: migration must preserve the same readiness budget as the
		// original wake, including a manifest override.
		StartupDeadlineS:       startupDeadlineForApp(app, acct.Plan),
		DisableStartupCPUBoost: dep.DisableStartupCPUBoost,
		ExecutionMode:          executionModeForApp(app),
		WorkerPushDelivery:     pushDelivery,
		Plan:                   acct.Plan,
		AccountID:              acct.ID,
		AppID:                  app.ID,
		DeploymentID:           dep.ID,
		SealedEnv:              sealedEnv.Entries,
		Sidecars:               sidecars,
		MainDependsOn:          mainDependencies,
		// ADR-590: plaintext and sealed inputs share one owned snapshot.
		// A lookup failure aborts migration before booting incomplete config.
		APIEnv: e.withPublicAPIURL(app, appendPlatformIdentity(
			runtimeValues.APIEnv,
			app, dep, acct, ins.NodeID, ins.ID, func() string {
				if node, err := e.store.ComputeNodeByID(ctx, ins.NodeID); err == nil {
					return stringValue(node.Region)
				}
				return ""
			}(),
		)),
		// ADR-031: per-app egress allowlist; same CIDR-string
		// flattening as the Wake path.
		EgressAllowlist:             prefixesToCIDRStrings(app.EgressAllowlist),
		EgressPorts:                 app.EgressPorts,
		EgressRevision:              app.EgressAllowlistRevision,
		PrivateNetworkCIDRs:         privateNetwork.CIDRs,
		PrivateNetworkAllowedCIDRs:  privateNetwork.AllowedCIDRs,
		PrivateNetworkFirewallRules: privateNetwork.FirewallRules,
		PrivateNetworkID:            privateNetwork.NetworkID,
		PrivateNetworkAddress:       privateNetwork.Address,
		// ADR-119: customer-supplied static egress IPv4
		// (BYOIP, Scale-only). Same threading as the Wake
		// path above.
		StaticEgressIP:       deploymentStaticEgressIP(app, dep, acct.Plan),
		StaticEgressExcluded: !state.ProductionDeploymentScope(dep.Scope),
		// Issue #460 / ADR-053 (PR-C): effective deployment runtime
		// port. 0 = legacy 8080 (vmmd wire default).
		Port: deploymentRuntimePort(dep),
		// Issue #460 / ADR-053, ADR-057 (PR-D): per-deployment
		// override readiness probe path. "" = legacy TCP-accept.
		HealthcheckPath:          healthcheckPath,
		ProbeHost:                e.probeHostFor(app, dep),
		HealthcheckGRPC:          healthcheckGRPC,
		HealthcheckGRPCService:   healthcheckGRPCService,
		RoutedPortRawTCP:         routedPortRawTCPForApp(dep, app, healthcheckPath, healthcheckGRPC),
		ImageHealthcheckRequired: imageHealthcheckRequiredFromDep(dep),
		ReadinessProbeJSON:       string(dep.OverrideReadinessProbe),
		LivenessProbeJSON:        string(dep.OverrideLivenessProbe),
		QuietPauseAfterMS:        e.quietPauseAfterMSFor(app, ins.Mode, privateNetwork.NetworkID),
		IdleLadderEligible:       pauseTierWorkload(app, ins.Mode, privateNetwork.NetworkID),
		IdleLadderGuardedPause:   idleLadderGuardedPause(app, ins.Mode, privateNetwork.NetworkID),
		// Issue #470 / PR #470-FU-B: per-deployment runner id
		// (e.g. "node22", "python312"). The sched sources it
		// from the apps row at Wake time and threads it onto
		// the vmmd AppSpec so the framework_ready DGRAM receipt
		// path can label
		// vmmd_guest_framework_warmup_seconds by runner. Empty
		// falls back to "unknown" in the histogram observer.
		Runtime:     app.Runtime,
		AppProtocol: app.AppProtocol,
	}, runtimeValues.Snapshot, nil
}

// MigrateLiveInstances (Tier A5 / ADR-066) is the live-instance
// counterpart to RebalanceOrphanedApps. Given a dying nodeID,
// it lists every live instance on that node (state in
// {WAKING, COLD_BOOTING, RUNNING, SNAPSHOTTING}) and runs the
// four-phase handoff via MigrationHarness.MigrateOne for each,
// capped by MigrateLiveMaxPerTick.
//
// Per-instance work is sequential within a single MigrateLiveInstances
// call (a future PR can fan-out via worker pool, but the lease
// clock + the per-instance gauge is simpler this way). The
// caller is the cmd/schedd drain watcher — same trigger shape
// as RebalanceOrphanedApps but on a different state filter.
//
// Returns the count of instances we attempted; per-instance
// outcomes land in schedd_live_migration_decisions_total.
//
// Failure modes:
//   - deadNodeID == e.ownerNodeID: nothing to do (can't migrate
//     from yourself to yourself); return 0 silently.
//   - ownerNodeID == "": legacy single-box posture; return 0
//     with a log.
//   - ListLiveInstancesOnNode error: propagate.
//   - per-instance harness error: logged Warn + metric, the
//     loop continues. A failed migration is left to the next
//     compute_node_changed re-fire (lease-expiry on the dying
//     vmmd clears the entry).
func (e *Engine) MigrateLiveInstances(ctx context.Context, deadNodeID string) (int, error) {
	if e.ownerNodeID == "" {
		e.log.Info("sched: live migrate skipped — no owner_node_id",
			"dead_node_id", deadNodeID)
		return 0, nil
	}
	if deadNodeID == "" || deadNodeID == e.ownerNodeID {
		return 0, nil
	}
	maxPerTick := api.MigrateLiveMaxPerTick
	if e.migrateLiveMaxPerTick > 0 {
		maxPerTick = e.migrateLiveMaxPerTick
	}
	liveInstances, err := e.store.ListLiveInstancesOnNode(ctx, deadNodeID, maxPerTick)
	if err != nil {
		return 0, fmt.Errorf("sched: live migrate: list: %w", err)
	}
	if len(liveInstances) == 0 {
		return 0, nil
	}
	if len(liveInstances) > maxPerTick {
		e.log.Info("sched: live migrate: capped",
			"dead_node_id", deadNodeID,
			"available", len(liveInstances),
			"cap", maxPerTick)
		liveInstances = liveInstances[:maxPerTick]
	}

	harness := NewMigrationHarness(ctx, e.store, e.vmm, e.ops, e.log,
		e.ownerNodeID, e.BuildAppSpecForMigration, e.ledger,
		e.resolveNodeCeiling)
	harness.SetMaxPerTick(maxPerTick)
	// Workstream B / Task #66: share the recovery-timeline
	// Platform so a successful Phase 4 ack emits
	// instance.migrated alongside the wake timeline.
	if e.events != nil {
		harness.WithEvents(e.events)
	}
	leaseSeconds := api.MigrateLiveLeaseSeconds
	if e.migrateLiveLeaseSeconds > 0 {
		leaseSeconds = e.migrateLiveLeaseSeconds
	}
	harness.SetLeaseSeconds(leaseSeconds)

	migrated, attempted := 0, 0
	// Task #61: when the recovery arbiter is wired, ask it for the
	// per-instance verdict before driving the 4-phase handoff. The
	// arbiter's Recreate verdict routes to Engine.RecreateInstance
	// (the dead-VM-shaped PARKED landing) and skips the migration
	// entirely — there is no usable snapshot to migrate, so the
	// 4-phase handoff would orphan the row. With no arbiter, the
	// legacy behaviour stands (every instance attempts the handoff).
	if e.recoveryArbiter != nil {
		if cn, lookupErr := e.store.ComputeNodeByID(ctx, deadNodeID); lookupErr == nil {
			for _, ins := range liveInstances {
				attempted++
				handled, dispatchErr := e.dispatchRecovery(ctx, cn, ins.ID)
				if dispatchErr != nil {
					e.log.Warn("sched: live migrate: dispatch failed",
						"instance_id", ins.ID, "from", deadNodeID,
						"to", e.ownerNodeID, "err", dispatchErr)
					continue
				}
				if handled {
					migrated++
					continue
				}
				if err := harness.MigrateOne(ctx, ins.ID, deadNodeID); err == nil {
					migrated++
				} else if errors.Is(err, state.ErrConflict) {
					e.log.Debug("sched: live migrate: peer conflict",
						"instance_id", ins.ID, "from", deadNodeID,
						"to", e.ownerNodeID)
				} else {
					e.log.Warn("sched: live migrate: instance failed",
						"instance_id", ins.ID, "from", deadNodeID,
						"to", e.ownerNodeID, "err", err)
				}
			}
			e.log.Info("sched: live migrate batch done",
				"dead_node_id", deadNodeID,
				"attempted", attempted, "migrated", migrated,
				"to_node", e.ownerNodeID)
			return attempted, nil
		}
	}
	for _, ins := range liveInstances {
		attempted++
		err := harness.MigrateOne(ctx, ins.ID, deadNodeID)
		if err == nil {
			migrated++
			continue
		}
		// ErrConflict is expected under contention (peer
		// re-owner / peer rollback); log Debug, not Warn.
		// Anything else is a per-instance failure; log Warn
		// and continue with the rest of the batch.
		if errors.Is(err, state.ErrConflict) {
			e.log.Debug("sched: live migrate: peer conflict",
				"instance_id", ins.ID, "from", deadNodeID,
				"to", e.ownerNodeID)
			continue
		}
		e.log.Warn("sched: live migrate: instance failed",
			"instance_id", ins.ID, "from", deadNodeID,
			"to", e.ownerNodeID, "err", err)
	}
	e.log.Info("sched: live migrate batch done",
		"dead_node_id", deadNodeID,
		"attempted", attempted, "migrated", migrated,
		"to_node", e.ownerNodeID)
	return attempted, nil
}

// MigrateRecoveryInstance dispatches one arbiter-approved RUNNING instance
// to a healthy destination node. Node-local schedds retain their fixed owner
// as the destination. The central control-plane schedd deliberately has no
// ownerNodeID, so it must run the normal capacity-aware chooser instead of
// treating the migration as a successful no-op. Keeping the single-instance
// adapter on Engine lets the recovery runner use the same four-phase handoff
// as the legacy notify path, while the arbiter remains the sole
// migrate-vs-recreate policy.
func (e *Engine) MigrateRecoveryInstance(ctx context.Context, instanceID string) error {
	if e == nil || e.store == nil {
		return nil
	}
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("sched: recovery migration: load instance %s: %w", instanceID, err)
	}
	if ins.NodeID == "" {
		return fmt.Errorf("sched: recovery migration: instance %s has no source node", instanceID)
	}
	destinationNodeID, err := e.recoveryMigrationDestination(ctx, ins)
	if err != nil {
		return err
	}
	if ins.NodeID == destinationNodeID {
		// A schedd must never hand an instance back to its current owner.
		// In particular, the source node's own recovery runner can observe
		// the row while a peer is racing to adopt it. Preserve that benign
		// node-local no-op; a central chooser returning the source instead is
		// a stale-registry failure and must remain visible for retry.
		if e.ownerNodeID != "" {
			return nil
		}
		return fmt.Errorf("sched: recovery migration: destination %s still owns instance %s", destinationNodeID, instanceID)
	}
	if ins.State != string(state.StateRunning) {
		return fmt.Errorf("sched: recovery migration: instance %s is %q, want running", instanceID, ins.State)
	}
	if e.vmm == nil {
		return fmt.Errorf("sched: recovery migration: vmmd router is not configured")
	}
	if e.ledger == nil {
		return fmt.Errorf("sched: recovery migration: node ledger is not configured")
	}
	metrics := e.ops
	if metrics == nil {
		metrics = wire.NewOpsMetrics("schedd")
	}
	harness := NewMigrationHarness(ctx, e.store, e.vmm, metrics, e.log,
		destinationNodeID, e.BuildAppSpecForMigration, e.ledger,
		e.resolveNodeCeiling)
	harness.SetMaxPerTick(1)
	leaseSeconds := api.MigrateLiveLeaseSeconds
	if e.migrateLiveLeaseSeconds > 0 {
		leaseSeconds = e.migrateLiveLeaseSeconds
	}
	harness.SetLeaseSeconds(leaseSeconds)
	if e.events != nil {
		harness.WithEvents(e.events)
	}
	return harness.MigrateOne(ctx, instanceID, ins.NodeID)
}

// recoveryMigrationDestination resolves where a recovery migration should
// land. A node-local schedd is already pinned to its owner. The central
// schedd has no owner by design, so use the same capacity, CPU, liveness, and
// app-affinity chooser as a normal wake. The source node is non-admitting by
// the time the recovery runner calls this method; the final self-check in the
// caller also protects against a briefly stale registry snapshot.
func (e *Engine) recoveryMigrationDestination(ctx context.Context, ins state.Instance) (string, error) {
	if e.ownerNodeID != "" {
		return e.ownerNodeID, nil
	}
	app, err := e.store.AppByID(ctx, ins.AppID)
	if err != nil {
		return "", fmt.Errorf("sched: recovery migration: load app %s: %w", ins.AppID, err)
	}
	acct, err := e.store.AccountByID(ctx, app.AccountID)
	if err != nil {
		return "", fmt.Errorf("sched: recovery migration: load account %s: %w", app.AccountID, err)
	}
	limits := api.MustLimitsFor(acct.Plan)

	release := e.lockApp(app.ID)
	defer release()
	placement, err := e.choosePlacementLocked(ctx, Request{
		AppID:           app.ID,
		DeploymentID:    ins.DeploymentID,
		Plan:            acct.Plan,
		RAMMB:           app.RAMMB,
		VCPU:            limits.VCPU,
		CPUMillicores:   effectiveAppCPUMillicores(app),
		MaxConcurrency:  app.MaxConcurrency,
		PreferredNodeID: app.NodeID,
	})
	if err != nil {
		return "", fmt.Errorf("sched: recovery migration: choose destination: %w", err)
	}
	if placement.NodeID == "" {
		return "", errors.New("sched: recovery migration: chooser returned an empty destination")
	}
	return placement.NodeID, nil
}

// ReconcileExpiredMigrations (Tier A6 / ADR-067 migrating-
// instance watchdog) is the per-tick work function that self-
// heals stuck state='migrating' rows that never committed (the
// new owner vmmd died mid-handoff, the network partition
// dropped the gRPC, the operator killed the new owner before
// the Phase-3 commit). The watchdog is the ONLY writer that
// can move a row out of 'migrating' without a peer commit —
// every Phase-4 path (CancelInstanceMigration) requires a
// peer, and the peer is the very thing that's gone.
//
// Per-instance decision (driven by compute_nodes.active for
// the row's current node_id, which is the OLD/dying vmmd —
// Phase 2 MarkInstanceMigrating did not flip node_id, only
// Phase 3 MigrateInstanceOwner does):
//
//  1. Active owner (compute_nodes.active = true): the row is
//     wedged but the dying vmmd is still up. Issue a
//     Store.ReinviteMigratingInstance conditional UPDATE that
//     flips state='migrating' → 'running', stamps migrated_at,
//     and clears lease_token. node_id stays on the OLD owner.
//     Bumps outcome="reinvited".
//  2. Dead owner (compute_nodes.active = false): the dying
//     vmmd is gone. Issue a Store.AbortMigratingInstance
//     conditional UPDATE that flips state='migrating' →
//     'parked' and clears lease_token. node_id is left on the
//     dead OLD owner (migrated_from_node_id is NULL pre-Phase-3;
//     the wake path dispatches via app.NodeID, not instance.
//     NodeID, so a dead instance.NodeID is harmless). Bumps
//     outcome="hard_deleted".
//  3. Conflict (RowsAffected() == 0): the lease expired or a
//     peer already committed/rolled back. Bumps
//     outcome="conflict" and drops silently.
//  4. Error (transient DB / lookup blip): bumps
//     outcome="error", logs Warn, continues.
//
// The conditional UPDATE predicates (state='migrating' AND
// lease_token=$1) are the load-bearing race-safety guarantee.
// A peer that committed while the watchdog was thinking fails
// the predicate and bumps outcome="conflict" (peer-wins); a
// peer that rolled back also fails the predicate (state is
// now 'parked' from CancelInstanceMigration).
//
// Returns (reconciled int, err error). reconciled is the
// number of rows that successfully transitioned out of
// 'migrating' (reinvited + hard_deleted). err is non-nil only
// on a fatal-but-recoverable issue (the input-set query
// failed); per-row failures are reported via the metric and
// the slog so a transient PG blip never stops the tick.
func (e *Engine) ReconcileExpiredMigrations(ctx context.Context) (int, error) {
	maxPerTick := api.MigratingWatchdogTickLimit
	if e.migratingWatchdogTickLimit > 0 {
		maxPerTick = e.migratingWatchdogTickLimit
	}
	leaseSeconds := api.MigrateLiveLeaseSeconds
	if e.migrateLiveLeaseSeconds > 0 {
		leaseSeconds = e.migrateLiveLeaseSeconds
	}
	// Function sources get at most half of the tick. Sources whose recovery
	// keeps failing stay expired, and must not starve ordinary migrations.
	attempted, recovered, err := e.reconcileExpiredFunctionMigrationSources(ctx, maxPerTick-maxPerTick/2)
	if err != nil {
		return 0, fmt.Errorf("sched: list expired function migration sources: %w", err)
	}
	maxPerTick -= attempted
	if maxPerTick < 1 {
		return recovered, nil
	}
	rows, err := e.store.ListExpiredMigrations(ctx, maxPerTick, time.Duration(leaseSeconds)*time.Second)
	if err != nil {
		return 0, fmt.Errorf("sched: reconcile expired migrations: list: %w", err)
	}
	if len(rows) == 0 {
		return recovered, nil
	}
	if len(rows) > maxPerTick {
		e.log.Info("sched: reconcile expired migrations: capped",
			"available", len(rows), "cap", maxPerTick)
		rows = rows[:maxPerTick]
	}
	reconciled := recovered
	for _, ins := range rows {
		tracked, err := functionMigrationSourceTracked(ctx, e.store, ins)
		if err != nil {
			e.log.Warn("sched: migration source ownership lookup failed", "instance_id", ins.ID, "err", err)
			continue
		}
		if tracked {
			continue
		}

		ownerActive, lookupErr := e.computeNodeActive(ctx, ins.NodeID)
		if lookupErr != nil {
			if e.ops != nil {
				e.ops.MigratingReconcileDecisions("error").Inc()
			}
			e.log.Warn("sched: reconcile expired migrations: owner lookup failed",
				"instance_id", ins.ID, "node_id", ins.NodeID, "err", lookupErr)
			continue
		}
		var recErr error
		if ownerActive {
			recErr = e.store.ReinviteMigratingInstance(ctx, ins.ID, ins.LeaseToken)
			if recErr == nil {
				if e.ops != nil {
					e.ops.MigratingReconcileDecisions("reinvited").Inc()
				}
				e.log.Info("sched: reconcile expired migrations: reinvited",
					"instance_id", ins.ID, "node_id", ins.NodeID)
				reconciled++
				continue
			}
		} else {
			recErr = e.store.AbortMigratingInstance(ctx, ins.ID, ins.LeaseToken)
			if recErr == nil {
				if e.ops != nil {
					e.ops.MigratingReconcileDecisions("hard_deleted").Inc()
				}
				e.log.Info("sched: reconcile expired migrations: hard_deleted",
					"instance_id", ins.ID, "node_id", ins.NodeID)
				reconciled++
				continue
			}
		}
		if errors.Is(recErr, state.ErrConflict) {
			if e.ops != nil {
				e.ops.MigratingReconcileDecisions("conflict").Inc()
			}
			e.log.Debug("sched: reconcile expired migrations: peer conflict",
				"instance_id", ins.ID, "err", recErr)
			continue
		}
		if e.ops != nil {
			e.ops.MigratingReconcileDecisions("error").Inc()
		}
		e.log.Warn("sched: reconcile expired migrations: instance failed",
			"instance_id", ins.ID, "err", recErr)
	}
	e.log.Info("sched: reconcile expired migrations batch done",
		"reconciled", reconciled, "attempted", len(rows))
	return reconciled, nil
}

// dispatchRecovery asks the recovery arbiter for the per-
// (node, instance) verdict and dispatches accordingly. Returns
// (handled bool, err error) — handled=true means the arbiter
// already disposed of the row (RecreateInstance transitioned it
// to PARKED), so the caller should skip its own per-instance
// work. handled=false means DecisionLiveMigrate (caller proceeds
// with migrate) or DecisionNone (caller should skip silently).
//
// nil arbiter ⇒ returns (false, nil) so legacy callers without
// the arbiter wired keep their pre-#1184 semantics (no behavior
// change). This is the nil-arbiter bootstrap path
// recovery_arbiter_test.go pins.
func (e *Engine) dispatchRecovery(ctx context.Context, node state.ComputeNode, instanceID string) (handled bool, err error) {
	if e.recoveryArbiter == nil {
		return false, nil
	}
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// Peer already removed the row — caller should skip.
			return true, nil
		}
		return false, fmt.Errorf("sched: dispatchRecovery: load %s: %w", instanceID, err)
	}
	switch e.recoveryArbiter.Decide(node, state.RecoveryInstance{
		ID:           ins.ID,
		State:        ins.State,
		AppID:        ins.AppID,
		DeploymentID: ins.DeploymentID,
	}) {
	case DecisionRecreate:
		// The arbiter's recreate verdict wins; the row transitions
		// to PARKED with kind='recovery_recreate' (Task #60). The
		// legacy migration-handoff path is skipped — there is
		// nothing to migrate.
		if recErr := e.RecreateInstance(ctx, ins.ID); recErr != nil {
			return false, recErr
		}
		return true, nil
	case DecisionNone:
		return true, nil
	case DecisionLiveMigrate:
		return false, nil
	}
	return false, nil
}

// ReconcileDeadNodeInstances closes the dead-node billing leak.
//
// The gap it fills: schedd's heartbeat sweep calls
// MarkComputeNodeInactive when a node stops answering, but that
// UPDATE touches only `compute_nodes` — instance rows are left
// untouched by design (placement reads node state; it does not
// rewrite instance state). Meanwhile meterd's sampler bills every row
// whose State.CountsForRAM() is true, with no node-liveness
// cross-check. So a vmmd that dies without transitioning its rows
// leaves them RUNNING indefinitely: the customer is billed for a VM
// that does not exist, and the phantom rows keep consuming the
// §6.2-2 RAM admission ceiling, suppressing real wakes.
//
// The sweep is deliberately conservative. A row is only failed when
// its node has been unreachable for DeadNodeReconcilerStalenessSeconds
// (120s) — one full heartbeat interval beyond the 90s window at which
// schedd itself declares a node dead. Failing sooner than schedd's own
// verdict would terminate instances on a node that is merely slow.
//
// After this schedd saw the store unavailable, the sweep also waits until it
// has read the store without interruption for the same window (ADR-1344 §5
// rule 4). After a store outage longer than 120 s every node's heartbeat is
// old because nobody could write one; failing rows then would terminate
// every running instance in the fleet, and vmmd would destroy the healthy
// VMs behind them.
//
// Per-row safety comes from the conditional UPDATE in
// FailRunningInstanceOnDeadNode: it rechecks state, owner, node liveness,
// and whether the recovery controller owns the lifecycle. If the node
// recovered, recovery began, or a peer already parked/evicted/migrated the
// row, RowsAffected() is 0, the store returns ErrConflict, and we count it
// as a peer-wins no-op rather than second-guessing the state machine. That
// is the same race-safety contract as ReconcileExpiredMigrations.
//
// FAILED (not PARKED) is the correct terminal state: no snapshot was
// taken, because the VM died with its host. Claiming PARKED would
// assert a snapshot that does not exist. FAILED is cold-bootable
// (ADR-005: snapshots are cache, not truth), so the customer's next
// request still serves — it just pays the cold-boot path.
//
// Returns (reconciled, err). err is non-nil only when the input-set
// query fails; per-row failures are logged and counted so one wedged
// row never stalls the sweep.
func (e *Engine) ReconcileDeadNodeInstances(ctx context.Context) (int, error) {
	staleness := time.Duration(api.DeadNodeReconcilerStalenessSeconds) * time.Second
	if e.deadNodeReconcilerStalenessSeconds > 0 {
		staleness = time.Duration(e.deadNodeReconcilerStalenessSeconds) * time.Second
	}
	now := time.Now().UTC()
	threshold := now.Add(-staleness)
	maxPerTick := api.DeadNodeReconcilerTickLimit

	rows, err := e.store.ListRunningInstancesOnDeadNodes(ctx, threshold, maxPerTick)
	e.deadNodeSettle.observe(err, now)
	if err != nil {
		return 0, fmt.Errorf("sched: reconcile dead-node instances: list: %w", err)
	}
	if len(rows) == 0 {
		return 0, nil
	}
	if ok, firstWait := e.deadNodeSettle.settled(now, staleness); !ok {
		if firstWait {
			e.log.Info("sched: reconcile dead-node instances: waiting for a full staleness window of store access",
				"candidates", len(rows), "staleness", staleness.String())
		}
		return 0, nil
	}
	if len(rows) == maxPerTick {
		// A full batch means there may be more waiting. Worth an
		// operator line: a whole node's fleet going dead at once is
		// exactly the "you broke something" event this sweep exists
		// to surface, not just silently repair.
		e.log.Info("sched: reconcile dead-node instances: batch at cap",
			"cap", maxPerTick)
	}

	reconciled := 0
	mayTakeOver := map[string]bool{}
	for _, ins := range rows {
		// ADR-1344 §4 phase 2: one lease read per node per tick.
		if e.takeoverGuard != nil {
			allowed, seen := mayTakeOver[ins.NodeID]
			if !seen {
				allowed = e.takeoverGuard.MayTakeOver(ctx, "dead_node_sweep", ins.NodeID)
				mayTakeOver[ins.NodeID] = allowed
			}
			if !allowed {
				continue
			}
		}
		recErr := e.store.FailRunningInstanceOnDeadNode(ctx, ins.ID, ins.NodeID, threshold)
		switch {
		case recErr == nil:
			// Release the admission reservation so a replacement
			// instance can be admitted immediately. Release is
			// idempotent and a no-op on unknown instances
			// (admission.go), so this is safe even when the
			// reservation was already freed by another path.
			e.ledger.Release(ins.ID)
			if e.ops != nil {
				e.ops.DeadNodeReconcileDecisions("failed").Inc()
			}
			e.log.Warn("sched: reconcile dead-node instances: failed orphaned instance",
				"instance_id", ins.ID, "app_id", ins.AppID, "node_id", ins.NodeID,
				"ram_mb", ins.RAMMB)
			if e.events != nil {
				e.events.EmitRecovery(ctx, events.InstanceFailedEvent{
					EmitAt:     time.Now().UTC(),
					InstanceID: ins.ID,
					AppID:      ins.AppID,
					NodeID:     ins.NodeID,
					Reason:     "liveness_lost",
				})
			}
			if ins.Mode == string(state.InstanceModeService) {
				e.scheduleServiceReconcile(ctx, ins.DeploymentID)
			} else if ins.Mode == string(state.InstanceModeWorker) {
				e.scheduleWorkerReconcile(ctx, ins.DeploymentID)
			}
			reconciled++
		case errors.Is(recErr, state.ErrConflict):
			// Node recovered, or a peer moved the row first. Benign
			// at the row level — but Task #62 source-ledger
			// backstop closes the billing side of the same race:
			// the peer's failure path might not have freed the
			// admission slot (the gateway-listener used to be the
			// only path that called Release on terminal transitions;
			// a peer that crashed before reaching it leaked the
			// slot). ResidentFor + Release is the idempotent
			// cleanup so the deadnode reconciler is the canonical
			// path for "row is no longer billable" regardless of
			// who moved it.
			if e.ledger.ResidentFor(ins.ID) {
				e.ledger.Release(ins.ID)
				e.log.Info("sched: reconcile dead-node instances: ledger backstop released",
					"instance_id", ins.ID, "node_id", ins.NodeID)
			}
			if e.ops != nil {
				e.ops.DeadNodeReconcileDecisions("conflict").Inc()
			}
			e.log.Debug("sched: reconcile dead-node instances: peer conflict",
				"instance_id", ins.ID, "err", recErr)
		default:
			if e.ops != nil {
				e.ops.DeadNodeReconcileDecisions("error").Inc()
			}
			e.log.Warn("sched: reconcile dead-node instances: transition failed",
				"instance_id", ins.ID, "node_id", ins.NodeID, "err", recErr)
		}
	}
	if reconciled > 0 {
		e.log.Warn("sched: reconcile dead-node instances batch done",
			"reconciled", reconciled, "attempted", len(rows))
	}
	return reconciled, nil
}

// computeNodeActive returns compute_nodes.active for the given
// nodeID. Returns false on ErrNotFound (the row was never
// registered, or was deleted) — a missing compute_node is
// always treated as inactive for the watchdog's purpose. Any
// other error is propagated.
func (e *Engine) computeNodeActive(ctx context.Context, nodeID string) (bool, error) {
	if nodeID == "" {
		return false, nil
	}
	cn, err := e.store.ComputeNodeByID(ctx, nodeID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return cn.Active, nil
}

// verifyPrimeLayer applies the deploy-time signature gate before any user code
// runs. Job deployments use it without creating a VM; request/service/worker
// modes call it immediately before their cold boot.
func (e *Engine) verifyPrimeLayer(ctx context.Context, appID, layer string) error {
	if e.verifier == nil {
		return nil
	}
	if err := e.verifier.Verify(ctx, layer, "sigs/"+layer+".sig"); err != nil {
		var p *api.Problem
		if errors.As(err, &p) && p.Code == api.CodeSigInvalid {
			e.log.Warn("prime: rejecting tampered layer", "app", appID, "layer", layer, "err", err)
			return err
		}
		e.log.Warn("prime: verifier i/o error", "app", appID, "layer", layer, "err", err)
		return api.NewProblem(503, api.CodeCapacity,
			"signature verification storage error",
			"The image signature store could not be read; retry shortly.").
			WithHeader("Retry-After", "5")
	}
	return nil
}

// Prime validates and activates a freshly-built deployment — step 6 of the
// deploy pipeline (spec §5). Request/service deployments retain the historical
// cold-boot + snapshot + park flow. Workers cold-boot once and remain RUNNING.
// Jobs are artifact-only here: executing their entrypoint belongs exclusively
// to invocation time.
func (e *Engine) Prime(ctx context.Context, appID, deploymentID string) (primeErr error) {
	release := e.lockApp(appID)
	defer release()
	if err := e.checkManagedPostgresAdmission(ctx, appID); err != nil {
		return err
	}

	app, acct, limits, err := e.resolveAppAccount(ctx, appID)
	if err != nil {
		return err
	}
	if !e.ownsApp(app) {
		return nil
	}

	// Load the deployment row so layerPath can read the rootfs_path imaged
	// stamped. Missing row (race with apid? — shouldn't happen, schedd only
	// primes after receiving snapshot_prime for a row imaged has already
	// built) is treated as a hard error.
	if primes, ok := e.store.(state.SnapshotPrimeHandoffStore); ok {
		unlock, lockErr := primes.AcquireSnapshotPrimeLock(ctx, deploymentID)
		if lockErr != nil {
			return primeActivationPending(lockErr)
		}
		defer unlock(context.WithoutCancel(ctx))
	}
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return fmt.Errorf("sched: prime: load deployment: %w", err)
	}
	if dep.AppID != appID {
		return state.ErrConflict
	}
	ctx, err = state.WithSnapshotPrimeAttempt(ctx, dep)
	if errors.Is(err, state.ErrSnapshotPrimeStale) {
		return nil // A delayed notification is not new execution authority.
	}
	if err != nil {
		return err
	}
	defer func() { primeErr = state.SnapshotPrimeAttemptError(ctx, primeErr) }()
	if e.validatorArtifactCheck != nil {
		if err := e.validatorArtifactCheck(ctx, appID, deploymentID); err != nil {
			return fmt.Errorf("sched: prime: validator artifact preflight: %w", err)
		}
	}
	if dep.EnvironmentWorkloadHeld() {
		return nil
	}
	if allowed, err := e.releaseAllowsPrime(ctx, dep); err != nil || !allowed {
		return err
	}
	// A branch's workloads stay dark until its data is ready: they read
	// their binding URLs at boot. That holds for the deployments the branch
	// made and for a pull request's build into its scope (ADR-20261113121342).
	// The branch data reconciler primes them once the data is ready.
	if ready, err := e.environmentBranchDataReady(ctx, dep.ID); err != nil || !ready {
		return err
	}
	app, err = state.ResolveAppForDeployment(ctx, e.store, app, dep)
	if err != nil {
		return fmt.Errorf("sched: prime: load workload settings: %w", err)
	}
	if err := securityQuarantineErr(dep); err != nil {
		return err
	}
	if handled, replayErr := e.replayPrimeActivation(ctx, app, dep); handled || replayErr != nil {
		return replayErr
	}
	primeLayer := layerKey(dep.RootfsKey, dep.ID)
	upgradeTarget, err := e.runtimeUpgradePrimeTarget(ctx, app, dep)
	if err != nil {
		return err
	}
	// ADR-20261017201013: cold rehearsals exercise startup at the trigger, including
	// startup failures. Verify the artifact without running a warm-up guest.
	if member, memberErr := e.store.ScenarioTestMemberByApp(ctx, appID); memberErr == nil && member.ColdStartJSON != "" {
		if !eligibleColdPrime(app, member, dep) || upgradeTarget != nil || executionModeForApp(app) == api.ExecutionModeJob {
			return state.ErrConflict
		}
		if err := e.verifyPrimeLayer(ctx, appID, primeLayer); err != nil {
			return err
		}
		if err := state.CheckSnapshotPrimeAttempt(ctx, e.store); err != nil {
			return err
		}
		return e.notifyPrimeActivation(ctx, func() error {
			return e.emitDeploymentReady(ctx, deploymentID, executionModeForApp(app), "", "rehearsal_cold_start")
		})
	} else if memberErr != nil && !errors.Is(memberErr, state.ErrNotFound) {
		return memberErr
	}
	// ADR-20261031193635: a deployment an environment branch created from its
	// parent's artifact activates without a boot. Its first request cold boots
	// and the branch then captures its own snapshots. Workers keep the normal
	// prime because they run continuously; jobs are artifact-only below.
	if mode := executionModeForApp(app); upgradeTarget == nil && (mode == api.ExecutionModeRequest || mode == api.ExecutionModeService) {
		lazy, err := e.environmentBranchDeployment(ctx, dep.ID)
		if err != nil {
			return err
		}
		if lazy {
			// Its branch's data is ready (checked above).
			if err := e.verifyPrimeLayer(ctx, appID, primeLayer); err != nil {
				return err
			}
			return e.emitDeploymentReady(ctx, deploymentID, mode, "", state.EnvironmentBranchActivationReason)
		}
	}
	if executionModeForApp(app) == api.ExecutionModeJob {
		// An agents-only app has no layer (ADR-20261223120000 §9).
		if app.Type != state.AppTypeAgents {
			if err := e.verifyPrimeLayer(ctx, appID, primeLayer); err != nil {
				return err
			}
		}
		if err := state.CheckSnapshotPrimeAttempt(ctx, e.store); err != nil {
			return err
		}
		return e.notifyPrimeActivation(ctx, func() error { return e.emitDeploymentReady(ctx, deploymentID, api.ExecutionModeJob, "", "") })
	}

	// Multi-node placement (issue #97 / ADR-025 axis 3): pick the
	// compute_node for this prime. Prime takes the same placement
	// path as Wake — single-box fleets degenerate to
	// "default-local" because the synthetic row carries the legacy
	// ceiling and there's no other active node.
	// Keep the initial snapshot near the app's assigned node when it fits.
	// The chooser still enforces liveness and CPU/RAM admission.
	primeConfiguredCPU := appCPUBookingMillicores(app)
	primeStartupCPU := primeConfiguredCPU
	if !dep.DisableStartupCPUBoost {
		primeStartupCPU = startupCPUBoostQuota(primeConfiguredCPU)
	}
	primePlacementRequest := Request{
		AppID: appID, Plan: acct.Plan,
		RAMMB: app.RAMMB, VCPU: appVCPUs(app), CPUMillicores: primeStartupCPU, MaxConcurrency: app.MaxConcurrency,
		BookedCPUMillicores: appCPUBookingMillicores(app),
		PreferredNodeID:     app.NodeID,
	}
	primePlacementRequest, err = e.withStaticEgressPlacement(ctx, primePlacementRequest, acct.ID, deploymentStaticEgressIP(app, dep, acct.Plan))
	if err != nil {
		return err
	}
	primePlacementRequest, err = e.withPendingLayerPlacement(ctx, primePlacementRequest, app, dep)
	if err != nil {
		return err
	}
	// Prime is a wake-shape event (gaps analysis 2026-07-23): the
	// instance is being created for the first time as part of a fresh
	// deploy, so it earns its own wake_id just like Engine.Wake
	// does. UUIDv7 time-orders it with the deploy timestamp. Same
	// fallback-to-v4 contract as Wake() above.
	primeWakeUUID, err := uuid.NewV7()
	if err != nil {
		// Same fallback contract as Wake() above. Review finding #6.
		primeWakeUUID = uuid.New()
		if e.ops != nil {
			e.ops.WakeIDV4Fallback().Inc()
		}
		e.log.Warn("prime: uuid.NewV7 failed, fell back to v4 — partial index time-ordering broken",
			"app", appID, "err", err)
	}
	primeWakeID := primeWakeUUID.String()
	createPrime := func(admitCtx context.Context, p Placement) (state.Instance, error) {
		return e.store.CreateInstanceWithMode(admitCtx, appID, deploymentID, string(state.StateColdBooting), app.RAMMB, p.NodeID, primeWakeID, instanceModeForApp(app))
	}
	ins, placement, _, err := e.createWithNodePlacement(ctx, primePlacementRequest, false, createPrime)
	if retry, werr := e.retryPendingLayerPlacement(ctx, &primePlacementRequest, deploymentID, err); werr != nil {
		return werr
	} else if retry {
		ins, placement, _, err = e.createWithNodePlacement(ctx, primePlacementRequest, false, createPrime)
	}
	if err != nil {
		if errors.Is(err, state.ErrAccountWorkerCapacity) {
			return api.ErrCapacity("The account worker replica limit is reached")
		}
		// ADR-193: see the wake path. Prime is cold boot by design, so a
		// node-full refusal here fails the deployment rather than the wake;
		// the typed Problem is what carries CodeCapacity to the deploy row.
		if capErr := e.nodeCapacityProblem(err); errors.Is(err, state.ErrNodeCapacity) {
			return capErr
		}
		return fmt.Errorf("sched: prime: create instance: %w", applicationStandardRuntimeProblem(err))
	}
	if err := e.bindSnapshotRecovery(ctx, ins, ""); err != nil {
		_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
		return err
	}
	primeCompleted := false
	defer func() {
		if !primeCompleted && ctx.Err() != nil {
			e.cleanupInterruptedPrime(ctx, appID, ins)
		}
	}()
	var provisionalPrimeCPUBoostUntil time.Time
	if err := e.checkCapturedApplicationStandardAdmission(ctx, ins.ID, app, acct, dep); err != nil {
		_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
		return err
	}
	if primeStartupCPU > primeConfiguredCPU {
		startupDeadline := time.Duration(startupDeadlineForApp(app, acct.Plan)) * time.Second
		if startupDeadline <= 0 {
			startupDeadline = 30 * time.Second
		}
		provisionalPrimeCPUBoostUntil = time.Now().Add(startupDeadline + fcvm.StartupCPUBoostTailDuration + 30*time.Second)
		if err := e.store.SetInstanceStartupCPUBoostUntil(ctx, ins.ID, &provisionalPrimeCPUBoostUntil); err != nil {
			_ = e.store.DeleteInstance(context.WithoutCancel(ctx), ins.ID)
			return fmt.Errorf("sched: prime: persist provisional startup CPU reservation: %w", err)
		}
	}
	e.emitInstanceChanged(ctx, ins.ID, appID, state.StateColdBooting, primeWakeID)

	if err := e.ledger.Admit(Request{
		Instance: ins.ID, AppID: appID, DeploymentID: deploymentID, DeploymentScope: dep.Scope, Plan: acct.Plan,
		RAMMB: app.RAMMB, VCPU: appVCPUs(app), CPUMillicores: primeConfiguredCPU, CPUStartupBoostMillicores: primeStartupCPU, CPUStartupBoostUntil: provisionalPrimeCPUBoostUntil, MaxConcurrency: app.MaxConcurrency,
		Kind:                KindSnapshotPrime,
		NodeID:              placement.NodeID,
		NodeCeilingMB:       placement.CeilingMB,
		VCPUBudget:          placement.VCPUBudget,
		CPUBudgetMillicores: placement.CPUBudgetMillicores,
	}); err != nil {
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "prime_admit_denied")
		return err
	}

	// Issue #96 / ADR-025 axis 2 / PR #116: the wake wire carries
	// StorageBackend keys for the base + layer ext4. vmmd resolves
	// them locally via Storage.Get before staging the chroot. The
	// local backend's Get maps the same keys to the same files the
	// legacy *_path fields used, so single-box behaviour is
	// preserved. See pkg/sched/paths.go baseKey / layerKey.
	//
	// PR-B (issue #460 / ADR-053 §Decision 1): env_secrets override
	// filtering — see Wake builder for the full contract. ColdBoot /
	// Prime shares the wake path; the dep row is the same one Wake
	// loaded (so no extra DB read).
	prepared, err := e.prepareDeploymentPrimeBoot(ctx, app, acct, limits, dep, placement, ins)
	if err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, prepared.RejectionReason)
		return err
	}
	runtimeInputs, spec := prepared.Inputs, prepared.Spec
	if upgradeTarget != nil && (spec.BaseKey != upgradeTarget.BaseKey() || spec.LayerKey != dep.RootfsKey) {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "prime_runtime_upgrade_artifact_mismatch")
		return fmt.Errorf("sched: prime: runtime upgrade artifact mismatch: %w", state.ErrConflict)
	}
	primeDelivery := bootInput{
		insID: ins.ID, appID: appID, accountID: acct.ID, wakeID: primeWakeID,
		secretDeliveries: prepared.SecretDeliveries,
		secretFence:      prepared.SecretFence,
		configFence:      prepared.ConfigFence,
	}
	deliveryFinalized := false
	defer func() {
		if !deliveryFinalized {
			e.recordAppSecretDelivery(ctx, primeDelivery, state.SecretDeliveryFailed, "runtime_start_failed")
		}
	}()
	// ADR-038 / Tier 3 phase 3: same verify path as Wake. Prime
	// is the deploy-pipeline first boot; a tampered layer here
	// means imaged shipped something that should never have been
	// allowed out, so the verifier rejection transitions the
	// deployment to DeployFailed the same way. The sig key
	// derivation matches pkg/rootfs/publishExt4's
	// "sigs/<layerKey>.sig" convention.
	if err := e.verifyPrimeLayer(ctx, appID, spec.LayerKey); err != nil {
		reason := "prime_sig_verify_io"
		var p *api.Problem
		if errors.As(err, &p) && p.Code == api.CodeSigInvalid {
			reason = "prime_sig_invalid"
		}
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", reason)
		e.ledger.Release(ins.ID)
		return err
	}

	// Per-call deadline (commit 1, spec §6.1). Same rationale as Wake:
	// Prime's vmmd call gets the ColdBootTimeout budget — a Prime
	// that takes longer is dead and the operator should restart
	// imaged's pipeline, not wait for a hung Firecracker. An app whose
	// ADR-138 startup deadline exceeds the spec window gets that much
	// longer (primeStartupExtension).
	if err := state.CheckSnapshotPrimeAttempt(ctx, e.store); err != nil {
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "prime_attempt_changed")
		return err
	}
	bootCtx, pcancel := context.WithTimeout(ctx, e.primeColdBootBudget(spec.StartupDeadlineS))
	defer pcancel()
	bootStartedAt := time.Now().UTC()
	// The boot RPC runs without the app lock, as wake's does (its Phase 3):
	// the admitted COLD_BOOTING row and ledger reservation already hold the
	// prime's place, the per-deployment prime lock keeps a second prime out,
	// and publication below is conditional on the row still being
	// COLD_BOOTING. Holding the lock for the whole cold boot (up to the
	// startup window) stalled every wake, scale-out and park of the app's
	// serving release during each deploy (deploy-path review P12).
	e.primeBoots.Store(ins.ID, struct{}{})
	e.unlockApp(appID)
	out, err := e.createRuntimeWithStandards(bootCtx, placement.NodeID, ins.ID, string(state.StateColdBooting), spec, nil, false)
	e.lockApp(appID)
	e.primeBoots.Delete(ins.ID)
	if err != nil {
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "prime_cold_boot_failed")
		return fmt.Errorf("sched: prime: cold boot: %w", err)
	}
	if out != nil && out.BaseScanGrace {
		// vmmd keeps booting a base with a newly found fixable CRITICAL for
		// apps already serving on it, but a new release must not start on
		// it (deploy-path review P5).
		e.bestEffortDestroy(ctx, placement.NodeID, ins.ID)
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "prime_base_scan_grace")
		return fmt.Errorf("sched: prime: %w", baseScanGracePrimeProblem(spec.BaseKey))
	}
	if out == nil || (upgradeTarget != nil && (out.Instance != ins.ID || out.Method != vmmdpb.WakeMethod_WAKE_COLD_BOOT || out.RestoreFallbackReason != "")) {
		e.bestEffortDestroy(ctx, placement.NodeID, ins.ID)
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "prime_cold_boot_identity_invalid")
		return fmt.Errorf("sched: prime: cold boot response does not prove the admitted candidate: %w", state.ErrConflict)
	}
	if primeStartupCPU > primeConfiguredCPU {
		boostUntil := time.Now().Add(fcvm.StartupCPUBoostTailDuration)
		if err := e.store.SetInstanceStartupCPUBoostUntil(ctx, ins.ID, &boostUntil); err != nil {
			e.ledger.Release(ins.ID)
			e.bestEffortDestroy(ctx, placement.NodeID, ins.ID)
			e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "prime_cpu_reservation_failed")
			return fmt.Errorf("sched: prime: persist startup CPU boost tail deadline: %w", err)
		}
		e.ledger.SetCPUStartupBoostUntil(ins.ID, boostUntil)
	}
	publication := state.RuntimeInstancePublication{
		AccountID: acct.ID, AppID: appID, InstanceID: ins.ID, NodeID: placement.NodeID, WakeID: primeWakeID,
		ExpectedState: string(state.StateColdBooting), Netns: out.Netns, HostIP: out.HostIP, GuestUID: int(out.LeaseUID), Fence: prepared.SecretFence, ConfigFence: prepared.ConfigFence, Inputs: &runtimeInputs,
		ReleaseConfig: prepared.ReleaseConfig,
	}
	if upgradeTarget != nil {
		publication.RuntimeUpgradeColdBoot = &state.RuntimeUpgradeColdBoot{
			TargetReleaseID: upgradeTarget.ID, BaseKey: spec.BaseKey, LayerKey: spec.LayerKey, StartedAt: bootStartedAt,
		}
	}
	if err := state.CheckSnapshotPrimeAttempt(ctx, e.store); err != nil {
		e.bestEffortDestroy(ctx, placement.NodeID, ins.ID)
		e.rollbackAdmittedInstance(ctx, ins.ID, appID, "prime_attempt_changed")
		return err
	}
	primed, err := e.publishPrimeRuntime(ctx, out, publication)
	if err != nil {
		if errors.Is(err, state.ErrFinancialBudgetHeld) {
			return errors.Join(err, e.retireFinancialBudgetRuntime(ctx, ins))
		}
		// Best-effort destroy; same rationale as Wake above. Uses a
		// detached context so a cancelled caller ctx doesn't make the
		// destroy fire-and-forget (it would still need its own
		// timeout).
		e.bestEffortDestroy(ctx, placement.NodeID, ins.ID)
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, appID, state.StateFailed, "wake_boot_error", "prime_record_runtime_failed")
		return fmt.Errorf("sched: prime: record runtime: %w", applicationStandardRuntimeProblem(err))
	}
	e.recordCommittedInstanceTransition(ctx, primed, state.StateColdBooting, state.StateRunning, appID, "state_transition", "")
	e.recordAppSecretDelivery(ctx, primeDelivery, state.SecretDeliveryDelivered, "")
	deliveryFinalized = true

	ins = primed
	if executionModeForApp(app) == api.ExecutionModeWorker {
		if err := e.emitDeploymentReady(ctx, deploymentID, api.ExecutionModeWorker, ins.ID, ""); err != nil {
			primeCompleted = ctx.Err() == nil
			return primeActivationPending(err)
		}
		primeCompleted = true
		return nil
	}

	// ADR-20261122200000: a developer environment's prime keeps running and
	// serves; its first capture happens at its first idle park.
	if upgradeTarget == nil && e.serveDeveloperPrime(ctx, app, limits, dep, ins) {
		primeCompleted = true
		return nil
	}

	// Request/service boot succeeded; capture the reusable init snapshot and
	// park the prime. Non-snapshot modes returned above.
	err = e.snapshotAndParkPrime(ctx, ins)
	primeCompleted = err == nil
	return err
}

// baseScanGracePrimeProblem refuses a new deployment on a runtime base whose
// scan found a fixable CRITICAL vulnerability. Releases already serving on
// it keep waking for api.BaseScanCriticalBootGrace.
func baseScanGracePrimeProblem(baseKey string) *api.Problem {
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeScanCritical,
		"Fixable CRITICAL vulnerability in base ext4",
		fmt.Sprintf("Gregale's base image %q has a fix-available CRITICAL vulnerability, so Gregale will not start new deployments on it until a patched base is published; releases already serving keep running. This is a platform problem, not your code", baseKey))
}

// cleanupInterruptedPrime releases only the instance created by the Prime
// call whose daemon context was cancelled. Leaving a cold_booting, running or
// snapshotting row behind would make the recovery sweep mistake it for a
// healthy prime that is still in flight. Destroy is idempotent in vmmd, so it
// also covers a cancellation racing a successful cold-boot RPC response.
func (e *Engine) cleanupInterruptedPrime(ctx context.Context, appID string, prime state.Instance) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*DestroyTimeout)
	defer cancel()

	if state.InstanceMode(prime.Mode) == state.InstanceModeWorker {
		dep, err := e.store.DeploymentByID(cleanupCtx, prime.DeploymentID)
		if err != nil {
			e.log.Warn("sched: interrupted prime: load deployment for cleanup", "deployment", prime.DeploymentID, "err", err)
			return
		}
		if dep.Status == state.DeployLive {
			// Readiness may have committed just before the daemon context was
			// cancelled. That is a completed handoff, so keep its VM intact.
			return
		}
	}
	current, stateErr := e.store.InstanceByID(cleanupCtx, prime.ID)
	if stateErr == nil {
		currentState := state.State(current.State)
		if currentState == state.StateParked || currentState == state.StateStopped {
			e.ledger.Release(prime.ID)
			return
		}
	}
	if stateErr != nil {
		e.log.Warn("sched: interrupted prime: inspect instance before cleanup", "instance", prime.ID, "err", stateErr)
	}
	if err := e.timedDestroy(cleanupCtx, prime.NodeID, prime.ID, DestroyTimeout); err != nil {
		e.log.Warn("sched: interrupted prime: destroy instance", "instance", prime.ID, "err", err)
		// A cancelled cold-boot RPC can have already written FAILED before the
		// daemon observed cancellation. Restore an active fence when teardown is
		// unconfirmed so recovery will not create a second VM beside it.
		if stateErr == nil && state.State(current.State) == state.StateFailed {
			e.transitionWithKind(cleanupCtx, prime.ID, appID, state.StateColdBooting,
				"wake_boot_error", "prime_shutdown_destroy_unconfirmed")
		}
		return
	}
	e.ledger.Release(prime.ID)
	if stateErr != nil {
		current, stateErr = e.store.InstanceByID(cleanupCtx, prime.ID)
		if stateErr != nil {
			e.log.Warn("sched: interrupted prime: reload instance after cleanup", "instance", prime.ID, "err", stateErr)
			return
		}
	}
	currentState := state.State(current.State)
	if currentState == state.StateParked || currentState == state.StateStopped || currentState == state.StateEvictingAccountDeleting {
		return
	}
	if !state.CanTransition(currentState, state.StateStopped) {
		e.log.Warn("sched: interrupted prime: cannot stop cleaned instance",
			"instance", prime.ID, "state", currentState)
		return
	}
	e.transitionWithKind(cleanupCtx, prime.ID, appID, state.StateStopped,
		"wake_boot_error", "prime_interrupted_by_scheduler_shutdown")
}

// watchdogColdBootFailurePrefix starts the deployment error the watchdog
// writes when it stops a priming guest at the cold-boot budget.
const watchdogColdBootFailurePrefix = "cold_boot_timeout: "

// refinesWatchdogStartupTimeout reports a prime failure that explains a
// deployment the watchdog already failed with its generic cold-boot timeout:
// vmmd's typed readiness problem for the stopped guest (for example a
// healthcheck that answered 503) says why the app was not ready.
//
// vmmd's catch-all "internal" is not a reason: when the watchdog stops the
// guest, vmmd's wait for readiness ends as "readiness: context canceled" with
// that code, and replacing the timeout with it told a Spring app that needed
// more than the 30 s default window that the platform had failed (2026-11-15
// agent eval, deployment 20b6a0a4).
func refinesWatchdogStartupTimeout(dep state.Deployment, cause error) bool {
	var problem *api.Problem
	return dep.Status == state.DeployFailed && dep.ErrorCode == api.CodeAppStartupTimeout &&
		strings.HasPrefix(dep.Error, watchdogColdBootFailurePrefix) &&
		errors.As(cause, &problem) && problem != nil && problem.Code != "" && problem.Code != vmmdCatchAllCode
}

// vmmdCatchAllCode is the Problem code vmmd gives a boot failure it did not
// classify (see nodeCausedBootFailure).
const vmmdCatchAllCode = "internal"

// projectServiceModeConflict reports a project service that was deployed as a
// worker and listens: the scan found nothing calling it, so the customer's fix
// is in Compose, not in gregale.yaml (ADR-20261029120000).
func (e *Engine) projectServiceModeConflict(ctx context.Context, appID, code string, cause error) (whycopy.ProjectServiceModeConflict, bool) {
	if code != api.CodeExecutionModeConflict || appID == "" {
		return whycopy.ProjectServiceModeConflict{}, false
	}
	conflict, ok := api.ParseExecutionModeConflict(cause.Error())
	if !ok || !conflict.ListeningWorker() {
		return whycopy.ProjectServiceModeConflict{}, false
	}
	app, err := e.store.AppByID(ctx, appID)
	if err != nil || app.ProjectID == "" || app.WorkloadName == "" {
		return whycopy.ProjectServiceModeConflict{}, false
	}
	return whycopy.ProjectServiceModeConflict{Service: app.WorkloadName, Conflict: conflict}, true
}

// markPrimeFailed closes the deployment lifecycle when the scheduler cannot
// produce the first snapshot. Prime already transitions its instance to
// FAILED, but historically the deployment row was left in SNAPSHOTTING, so
// the API kept reporting "no live deployment" without an actionable deploy
// failure. This runs after the original error has been logged and is
// intentionally best-effort: the prime error remains the scheduler's primary
// signal, while the persisted deployment/stage state is the customer-facing
// recovery path.
func (e *Engine) markPrimeFailed(ctx context.Context, deploymentID string, cause error) {
	if deploymentID == "" || cause == nil || errors.Is(cause, state.ErrSnapshotPrimeStale) {
		return
	}
	// The notification handler may be unwinding because the scheduler is
	// shutting down. Keep the terminal state write independent of that
	// cancellation, but bound it so shutdown cannot wait on a wedged database.
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	dep, err := e.store.DeploymentByID(markCtx, deploymentID)
	if err != nil {
		e.log.Warn("sched: prime failure: load deployment", "deployment", deploymentID, "err", err)
		return
	}
	// A duplicate notification can arrive after another worker has already
	// completed or terminally failed the deployment. Do not let a late prime
	// error overwrite a successful/live or independently terminal result,
	// except the watchdog's generic cold-boot timeout: it stops the priming
	// guest first, so vmmd's reason for that guest arrives after it (#5709).
	if dep.Status == state.DeployLive || dep.Status.IsTerminal() && !refinesWatchdogStartupTimeout(dep, cause) {
		return
	}

	markCtx, err = state.WithSnapshotPrimeFailure(markCtx, cause, dep)
	if err != nil {
		return // Failure belongs to an attempt that no longer owns this row.
	}

	problem := api.ErrDeployFailed(cause.Error())
	code := api.CodeDeployFailed
	var upstream *api.Problem
	var captureTimeout *snapshotCaptureTimeoutError
	var observed any
	capacity := customerCapacityProblem(cause)
	if capacity != nil {
		problem, code = capacity, capacity.Code
	} else if errors.As(cause, &upstream) && upstream != nil && upstream.Code != "" {
		problem = upstream
		code = upstream.Code
	} else if errors.As(cause, &captureTimeout) {
		// The app booted and passed its health check; the capture after it
		// ran out of its own budget. Naming the cold-boot budget here sent
		// customers to raise startup_deadline_s (production-us 2026-11-27).
		problem = api.NewProblem(422, api.CodeStageSnapshotPrepareTimeout,
			"snapshot capture exceeded its budget",
			fmt.Sprintf("startup_phase=snapshot_capture: the app passed its health check; capturing its first snapshot exceeded the %s capture budget", captureTimeout.budget))
		code = problem.Code
		observed = whycopy.SnapshotCaptureTimeout{Budget: captureTimeout.budget}
	} else if errors.Is(cause, context.DeadlineExceeded) || status.Code(cause) == codes.DeadlineExceeded {
		// The outer scheduler RPC budget can expire before vmmd has time to
		// return its more specific guest-startup or handler-readiness Problem.
		// Persist that third failure class explicitly instead of collapsing it
		// into deploy_failed. Prime retryability still keys off the original
		// cause returned by Prime, so this customer-facing classification does
		// not change retry behavior.
		// Name the budget the prime actually had: an app with a raised
		// startup_deadline_s gets more than the plain cold-boot budget, and
		// the message used to print 35 s regardless (deploy-path probe
		// 2026-11-21, R3-2).
		var startupDeadlineS int32
		if app, appErr := e.store.AppByID(markCtx, dep.AppID); appErr == nil {
			startupDeadlineS = int32(min(app.Manifest.StartupDeadlineS, 1<<31-1)) //nolint:gosec // clamped to int32
		}
		problem = api.NewProblem(422, api.CodeStageSnapshotPrepareTimeout,
			"snapshot prime exceeded the scheduler deadline",
			fmt.Sprintf("startup_phase=scheduler_timeout: snapshot prime exceeded the %s cold-boot RPC budget", e.primeColdBootBudget(startupDeadlineS)))
		code = problem.Code
	}
	serviceConflict, isServiceConflict := e.projectServiceModeConflict(markCtx, dep.AppID, code, cause)
	if isServiceConflict {
		observed = serviceConflict
	}
	// The fix names this app and deployment, not <slug> (ADR-20261123230000).
	values := whycopy.Values{Deployment: deploymentID}
	crash := whycopy.StartupCrash{Output: cause.Error()}
	if app, appErr := e.store.AppByID(markCtx, dep.AppID); appErr == nil {
		values.App = app.Slug
		crash.App, crash.Scope, crash.Preview = startupCrashEnvironment(app, dep)
		if code == api.CodeAppStartupCrash {
			e.startupCrashSecrets(markCtx, app, dep, &crash)
		}
	}
	if code == api.CodeAppStartupCrash {
		observed = crash
	}
	_ = whycopy.Decorate(problem, code, observed)
	_ = whycopy.Complete(problem, values)

	message := "snapshot prime failed: " + cause.Error()
	if capacity != nil {
		// The node-budget refusal's own text names nodes and their ledgers.
		message = "snapshot prime failed: " + capacity.Detail
	}
	if code == vmmdCatchAllCode && strings.Contains(cause.Error(), whycopy.ArtifactStorageFailedDetail) {
		// vmmd withheld the store's own text (storageSafeProblem).
		code = api.CodeDeployFailed
		message = whycopy.ArtifactStorageFailedDetail
		problem.Hint, problem.Why, problem.Fix = whycopy.ArtifactStorageFailure()
	}
	switch code {
	case api.CodeStageSnapshotPrepareTimeout:
		message = "snapshot prime failed: " + problem.Error()
	case api.CodeBeforeCheckpointFailed:
		// Keep the customer-facing deployment row independent of vmmd's
		// transport wording and any guest-local callback detail.
		message = "snapshot prime failed: before_checkpoint callback did not complete successfully"
	case api.CodeExecutionModeConflict:
		if isServiceConflict {
			// A project deploy shows only this message per service, so it
			// names the Compose fix itself (ADR-20261029120000).
			message += fmt.Sprintf("; %s listens on port %d, so if other services call it give it expose: [\"%d\"] in Compose",
				serviceConflict.Service, serviceConflict.Conflict.Port, serviceConflict.Conflict.Port)
		}
	}
	// Status and the active stage commit together under the attempt guard.
	if _, err := e.store.SetDeploymentFailedEx(markCtx, deploymentID, code, message, problem.Hint, problem.Why, problem.Fix, nil); err != nil && !errors.Is(err, state.ErrSnapshotPrimeStale) {
		e.log.Warn("sched: prime failure: mark deployment failed", "deployment", deploymentID, "err", err)
	}
}

// Park snapshots a RUNNING request/service instance and frees its RAM (idle
// reaper, spec §4.3). A resident WARM instance is already paused and has no
// second snapshot to capture, so it is destroyed directly and lands in PARKED.
// Worker/job instances have no reusable snapshot contract, so an explicit park
// stops and destroys them instead. Acquires the app lock; the reaper calls it
// per selected instance. The reaper builds its selection without the lock, so
// we re-read under the lock and skip anything no longer parkable (a concurrent
// wake/park already moved it).
func (e *Engine) Park(ctx context.Context, instanceID string) error {
	return e.park(ctx, instanceID, nil)
}

// ParkIdle is Park for an instance a reaper chose from its tick snapshot.
// That view can be minutes old by the time a later park of the same tick
// runs, so the choice is re-checked against the fresh row and fresh guest
// activity under the app lock, before the row leaves RUNNING: SNAPSHOTTING
// has no way back. ErrParkActivity reports an instance left running.
func (e *Engine) ParkIdle(ctx context.Context, instanceID string, check IdleParkCheck) error {
	return e.park(ctx, instanceID, &check)
}

func (e *Engine) park(ctx context.Context, instanceID string, check *IdleParkCheck) error {
	ins, err := e.lockedParkable(ctx, instanceID)
	if err != nil {
		return err
	}
	if ins == nil {
		e.releaseIfNoLongerResident(ctx, instanceID)
		return nil
	}
	if check != nil && state.State(ins.State) == state.StateRunning {
		if reason := check.activity(ctx, *ins); reason != "" {
			e.unlockApp(ins.AppID)
			e.log.Info("sched: park: fresh activity kept the instance running",
				"instance", ins.ID, "app", ins.AppID, "reason", reason)
			return fmt.Errorf("%w: %s", ErrParkActivity, reason)
		}
	}
	if state.State(ins.State) == state.StateFrozen {
		defer e.unlockApp(ins.AppID)
		e.parkFrozenLocked(ctx, *ins, "park")
		return nil
	}
	if state.State(ins.State) == state.StateWarm {
		defer e.unlockApp(ins.AppID)
		if err := e.timedDestroy(ctx, ins.NodeID, instanceID, DestroyTimeout); err != nil {
			return fmt.Errorf("sched: park warm instance: destroy %s: %w", instanceID, err)
		}
		e.ledger.Release(instanceID)
		e.transition(ctx, instanceID, ins.AppID, state.StateParked)
		if ins.Mode == string(state.InstanceModeService) {
			e.scheduleServiceReconcile(ctx, ins.DeploymentID)
		}
		return nil
	}
	if mode := state.InstanceMode(ins.Mode); mode == state.InstanceModeWorker || mode == state.InstanceModeJob {
		// StopInstance owns the mode-aware signal/grace/destroy sequence, but
		// it must acquire the same app lock, so release this lock first.
		e.unlockApp(ins.AppID)
		_, err := e.StopInstance(ctx, instanceID, StopOptions{})
		return err
	}
	defer e.unlockApp(ins.AppID)
	if err := e.snapshotAndPark(ctx, *ins); err != nil {
		return err
	}
	// Park is also used by operator and quota paths, not only the request
	// reaper. A service replica that reaches PARKED through one of those paths
	// must still trigger the desired-count reconciler; otherwise the service
	// can remain below its configured floor without another lifecycle event.
	if ins.Mode == string(state.InstanceModeService) {
		e.scheduleServiceReconcile(ctx, ins.DeploymentID)
	}
	return nil
}

// ParkWithReason is the meterd-triggered variant (M7, spec §4.7). It
// delegates to Park and stamps a structured log line with the reason
// ("quota_exceeded_free", "manual_admin", etc) so the audit trail can
// answer "why was this instance parked?" without grepping the code.
func (e *Engine) ParkWithReason(ctx context.Context, instanceID, reason string) error {
	err := e.Park(ctx, instanceID)
	if err != nil {
		e.log.Warn("sched: park_with_reason failed", "instance", instanceID, "reason", reason, "err", err)
		return err
	}
	e.log.Info("sched: park_with_reason", "instance", instanceID, "reason", reason)
	return nil
}

// reconcileAppAdmission repairs this process's ledger from durable instance
// states. It is app-scoped and is called only on a would-be concurrency
// rejection. Terminal rows release their reservation; snapshotting and
// migrating rows keep RAM but no longer consume an app serving slot.
// reservationAuditInterval is how often a scheduler reconciles its ledger
// with the instance rows. A peer scheduler can move an instance this ledger
// holds (an operator intent any schedd may claim): request wakes repaired
// that at their cap, but nothing else did until the scheduler restarted.
const reservationAuditInterval = time.Minute

// ReleaseStaleReservations reconciles every app this ledger holds
// reservations for with its instance rows, under the app's lock, and returns
// how many reservations it released.
func (e *Engine) ReleaseStaleReservations(ctx context.Context) int {
	released := 0
	for _, appID := range e.ledger.AppsWithReservations() {
		if ctx.Err() != nil {
			break
		}
		e.lockApp(appID)
		n, err := e.reconcileAppAdmission(ctx, appID)
		e.unlockApp(appID)
		if err != nil {
			e.log.Warn("sched: reservation audit", "app", logsanitize.Field(appID), "err", err)
			continue
		}
		if n > 0 {
			e.log.Info("sched: reservation audit released stale reservations", "app", logsanitize.Field(appID), "instances", n)
			released += n
		}
	}
	return released
}

// releaseIfNoLongerResident frees this ledger's reservation for an instance
// another scheduler already parked, stopped or failed. A park that finds the
// row gone from RUNNING used to return without touching the ledger, so the
// owner kept counting an instance a peer had moved (an operator intent any
// schedd may claim, or a drain a non-owner ran) until it restarted.
func (e *Engine) releaseIfNoLongerResident(ctx context.Context, instanceID string) {
	if !e.ledger.ResidentFor(instanceID) {
		return
	}
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil || state.State(ins.State).CountsForRAM() {
		return
	}
	e.ledger.Release(instanceID)
	e.log.Info("sched: released the reservation of an instance a peer moved", "instance", instanceID, "app", logsanitize.Field(ins.AppID), "state", ins.State)
}

// admitWithStaleRepair is ledger.Admit that, when the ledger refuses at the
// app's concurrency cap, releases the app's stale reservations (rows no
// longer resident) and tries once more. The request gates do this before
// their cap decision, but explicit-deployment admissions bypass the gates,
// so a reservation left behind by a stopped instance refused them until
// schedd restarted (prod test 2026-11-15: every immediate-rollout
// verification of an app with one leaked slot got 429 and the deploy
// failed deployment_verification_unavailable, while ordinary wakes worked).
func (e *Engine) admitWithStaleRepair(ctx context.Context, appID string, req Request) error {
	err := e.ledger.Admit(req)
	var prob *api.Problem
	if err == nil || !errors.As(err, &prob) || prob.Code != api.CodePlanLimitConcur {
		return err
	}
	repaired, reconcileErr := e.reconcileAppAdmission(ctx, appID)
	if reconcileErr != nil {
		e.log.Warn("sched: reconcile stale admission after cap refusal", "app", logsanitize.Field(appID), "err", reconcileErr)
		return err
	}
	if repaired == 0 {
		return err
	}
	e.log.Info("sched: released stale admission after cap refusal", "app", logsanitize.Field(appID), "instances", repaired)
	return e.ledger.Admit(req)
}

func (e *Engine) reconcileAppAdmission(ctx context.Context, appID string) (int, error) {
	instances, err := e.admissionRepairRows(ctx, appID)
	if err != nil {
		return 0, err
	}
	sourceIDs := make(map[string]bool)
	if sources, ok := e.store.(state.FunctionMigrationSourceStore); ok {
		ids, err := sources.ListFunctionMigrationSourceInstances(ctx, appID)
		if err != nil {
			return 0, err
		}
		for _, id := range ids {
			sourceIDs[id] = true
		}
	}
	repaired := 0
	for _, ins := range instances {
		current := state.State(ins.State)
		if current.CountsForConcurrency() {
			continue
		}
		// Physical source ownership still holds its slot.
		if sourceIDs[ins.ID] {
			continue
		}
		if current.CountsForRAM() {
			e.ledger.BeginSnapshot(ins.ID)
			continue
		}
		if e.ledger.ResidentFor(ins.ID) {
			e.ledger.Release(ins.ID)
			repaired++
		}
	}
	return repaired, nil
}

// admissionRepairRows returns the instance rows reconcileAppAdmission
// judges: the rows this ledger holds for appID, read by ID (ADR
// 20261103131546). Only a held row can be released or moved to snapshot
// accounting; reading the app's whole wake history, as before, read every
// retained wake of the busiest apps on each wake refused at their cap. A
// store without InstancesByIDsReader reads the history.
func (e *Engine) admissionRepairRows(ctx context.Context, appID string) ([]state.Instance, error) {
	reader, ok := e.store.(state.InstancesByIDsReader)
	if !ok {
		return e.store.ListInstancesForApp(ctx, appID)
	}
	held := e.ledger.InstancesForApp(appID)
	if len(held) == 0 {
		return nil, nil
	}
	rows, err := reader.InstancesByIDs(ctx, held)
	if err != nil {
		return nil, err
	}
	out := make([]state.Instance, 0, len(rows))
	for _, id := range held {
		if ins, ok := rows[id]; ok && ins.AppID == appID {
			out = append(out, ins)
		}
	}
	return out, nil
}

// deletedAppCleanupStates are the states ReconcileLifecycleInstance acts on:
// live rows and rows an account deletion is evicting.
func deletedAppCleanupStates() []string {
	return append(state.LiveStates(), string(state.StateEvictingAccountDeleting))
}

// appMustPark reports whether no instance of app may stay live: the app is
// evicted_cold, its account is suspended or abuse-held, or its billing
// subject has reached its monthly spend cap. account is the app's resource
// account (state.AppResourceAccount); for a company app whose organization
// owns its resources, its ID is the creator's and the organization's cap
// governs (ADR-20261030093512, as spendCapSubject). The cap check is cached
// and fails open (OverageChecker), so a transient read error never parks an
// app. An app outside its subject's plan parks too (ADR-20261103131742),
// with the same cached, fail-open read.
func (e *Engine) appMustPark(ctx context.Context, app state.App, account state.Account) bool {
	if app.Status == state.AppEvictedCold || account.Status == state.AccountSuspended || account.AbuseHeld() {
		return true
	}
	if e.spendCapReached(ctx, account.ResourceOwnerID()) {
		return true
	}
	_, _, over := e.planOverage(ctx, app, account)
	return over
}

// parkSparesPrimeBoots reports whether a park of app leaves a deploy's
// snapshot prime to finish its boot. Prime boots without the app lock
// (deploy-path review P12) and snapshots and parks its own instance, so an
// app the customer parked keeps no resident VM either way; destroying the
// boot instead failed every deploy to a parked app ("teardown in progress",
// 2026-11-16 journeys). A suspended, abuse-held, capped or over-plan app
// still loses the prime.
func (e *Engine) parkSparesPrimeBoots(ctx context.Context, app state.App, account state.Account) bool {
	if app.Status != state.AppEvictedCold {
		return false
	}
	unparked := app
	unparked.Status = state.AppActive
	return !e.appMustPark(ctx, unparked, account)
}

// ParkApp tears down every live instance of an app whose lifecycle has already
// been changed to evicted_cold by apid. The app-level park endpoint is
// asynchronous: apid owns the app status write, while schedd owns instance
// snapshots, VM destruction, and instance-state transitions.
//
// The operation is deliberately idempotent. A duplicate notification, a
// retry, or the periodic reconciliation sweep may all call this method. The
// per-app lock serializes it with Wake/Park, and the instance is re-read under
// that lock before each action so a concurrent lifecycle change cannot cause a
// second snapshot or destroy.
//
// It returns the number of instances that were successfully moved out of a
// live state. An app that was unparked before the notification was handled is
// ignored; the status check prevents an old `parked` notification from
// tearing down a newly-woken app.
//
// Besides an evicted_cold app, a suspended or abuse-held account and an
// account at its monthly spend cap (ADR-1162) also park every live instance.
func (e *Engine) ParkApp(ctx context.Context, appID string) (int, error) {
	if appID == "" {
		return 0, fmt.Errorf("sched: park app: empty app id")
	}

	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return 0, fmt.Errorf("sched: park app: load app %s: %w", appID, err)
	}
	// In the split-node topology every schedd receives the notification.
	// Only the owner may mutate the app's instances. Empty owner/node values
	// preserve the legacy single-box and pre-sharding test posture.
	if !e.ownsApp(app) {
		return 0, nil
	}
	account, accountErr := state.AppResourceAccount(ctx, e.store, app)
	if accountErr != nil {
		return 0, fmt.Errorf("sched: park app: load account %s: %w", app.AccountID, accountErr)
	}
	if !e.appMustPark(ctx, app, account) {
		return 0, nil
	}

	release := e.lockApp(appID)
	defer release()

	// Re-check after acquiring the lock. A wake may have won the race with
	// the notification and explicitly unparked the app while we waited.
	app, err = e.store.AppByID(ctx, appID)
	if err != nil {
		return 0, fmt.Errorf("sched: park app: reload app %s: %w", appID, err)
	}
	if !e.ownsApp(app) {
		return 0, nil
	}
	account, accountErr = state.AppResourceAccount(ctx, e.store, app)
	if accountErr != nil {
		return 0, fmt.Errorf("sched: park app: reload account %s: %w", app.AccountID, accountErr)
	}
	if !e.appMustPark(ctx, app, account) {
		return 0, nil
	}

	if handled, count, coldErr := e.parkScenarioCold(ctx, appID); handled {
		return count, coldErr
	}
	sparePrimes := e.parkSparesPrimeBoots(ctx, app, account)

	// The reaper calls ParkApp for every parked app on every tick, so read
	// live rows only: a parked app's history holds thousands of rows, each
	// of which was re-read below (about 1,000 lookups a second on
	// production-us for five parked apps).
	instances, err := e.liveInstancesForApp(ctx, appID)
	if err != nil {
		return 0, fmt.Errorf("sched: park app: list instances %s: %w", appID, err)
	}

	acted := 0
	var errs []error
	for _, candidate := range instances {
		fresh, err := e.store.InstanceByID(ctx, candidate.ID)
		if err != nil {
			if errors.Is(err, state.ErrNotFound) {
				continue
			}
			errs = append(errs, fmt.Errorf("instance %s: reload: %w", candidate.ID, err))
			continue
		}

		switch state.State(fresh.State) {
		case state.StateWarm:
			// A warm-pool VM is already paused; app eviction only needs
			// the same hard teardown as an in-flight wake. Do not route it
			// through snapshotAndPark because there is no live guest left
			// to capture.
			if destroyErr := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); destroyErr != nil {
				errs = append(errs, fmt.Errorf("instance %s: destroy warm VM: %w", fresh.ID, destroyErr))
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
			acted++
		case state.StateRunning:
			if mode := state.InstanceMode(fresh.Mode); mode == state.InstanceModeWorker || mode == state.InstanceModeJob {
				// Worker/job instances are durable workload processes, not
				// snapshot cache entries. App eviction therefore follows the
				// signal/grace/destroy path even when the row is RUNNING.
				opts := e.workerStopOptions(app)
				if _, stopErr := e.vmm.StopInstanceOnNode(ctx, fresh.NodeID, fresh.ID, opts.Signal, opts.GraceSeconds); stopErr != nil {
					e.log.Warn("sched: park app: stop worker/job signal failed; falling through to destroy", "instance", fresh.ID, "err", stopErr)
				}
				if destroyErr := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); destroyErr != nil {
					errs = append(errs, fmt.Errorf("instance %s: destroy worker/job: %w", fresh.ID, destroyErr))
					continue
				}
				e.ledger.Release(fresh.ID)
				e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
				acted++
				continue
			}
			if account.AbuseHeld() || state.IsFork(fresh.Mode) {
				// ADR-361: never snapshot a guest from an abuse-held
				// account; a release would restore the offending process.
				// ADR-732: a fork holds a copy of production memory and is
				// never snapshotted either; parking its app ends it.
				if destroyErr := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); destroyErr != nil {
					errs = append(errs, fmt.Errorf("instance %s: destroy abuse-held VM: %w", fresh.ID, destroyErr))
					continue
				}
				e.ledger.Release(fresh.ID)
				e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
				acted++
				continue
			}
			// snapshotAndPark owns the full RUNNING → SNAPSHOTTING →
			// PARKED path and the resident-ledger release.
			if err := e.snapshotAndPark(ctx, fresh); err != nil {
				errs = append(errs, fmt.Errorf("instance %s: snapshot and park: %w", fresh.ID, err))
				continue
			}
			acted++
		case state.StateFrozen:
			// A frozen VM is still resident. ParkApp skipped it, so
			// `gregale park`, account suspension and the parked-app sweep
			// left it frozen while the park waited (Hunt 12 H12-53).
			e.parkFrozenLocked(ctx, fresh, "park")
			acted++
		case state.StateWaking, state.StateColdBooting:
			if _, priming := e.primeBoots.Load(fresh.ID); priming && sparePrimes {
				continue
			}
			// A wake drops appMu during the vmmd RPC. If the park
			// notification wins that interleaving, destroy the in-flight
			// VM and land the row in STOPPED; the wake's phase-4 re-read
			// will then discard its result. This prevents an app parked
			// during a cold wake from becoming RUNNING after the park.
			if err := e.timedDestroy(ctx, fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
				errs = append(errs, fmt.Errorf("instance %s: destroy in-flight wake: %w", fresh.ID, err))
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
			acted++
		case state.StateSnapshotting:
			if mode := state.InstanceMode(fresh.Mode); mode != state.InstanceModeWorker && mode != state.InstanceModeJob {
				continue
			}
			// A legacy worker/job row may already be in SNAPSHOTTING from
			// before mode-aware activation. Eviction must drain it rather
			// than leave a non-snapshot workload wedged in that state.
			if err := e.timedDestroy(context.WithoutCancel(ctx), fresh.NodeID, fresh.ID, DestroyTimeout); err != nil {
				errs = append(errs, fmt.Errorf("instance %s: destroy snapshotting worker/job: %w", fresh.ID, err))
				continue
			}
			e.ledger.Release(fresh.ID)
			e.transition(ctx, fresh.ID, fresh.AppID, state.StateStopped)
			acted++
		}
	}
	if !account.Active() {
		e.ops.ObserveAccountLifecycleViolations(acted)
	}

	return acted, errors.Join(errs...)
}

// ReconcileLifecycleInstance destroys a VM whose parent app or account is in
// a deletion state. Deletion notifications are only hints, so this method is
// also called by the durable reaper sweep. It is intentionally idempotent:
// Destroy is routed through vmmd's idempotent endpoint, ledger.Release ignores
// unknown reservations, and a second pass sees either STOPPED or the terminal
// account-deletion state.
//
// App deletion lands in STOPPED because the instance row remains useful for
// normal retention and the app can be recreated with the same slug. Account
// deletion lands in StateEvictingAccountDeleting because DeleteAccount's
// 30-day grace walk owns removal of the historical row.
func (e *Engine) ReconcileLifecycleInstance(ctx context.Context, instanceID string) (bool, error) {
	if instanceID == "" {
		return false, fmt.Errorf("sched: lifecycle reconcile: empty instance id")
	}

	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return false, fmt.Errorf("sched: lifecycle reconcile: load instance %s: %w", instanceID, err)
	}
	app, err := e.store.AppByID(ctx, ins.AppID)
	if err != nil {
		return false, fmt.Errorf("sched: lifecycle reconcile: load app %s: %w", ins.AppID, err)
	}
	if !e.ownsApp(app) {
		return false, nil
	}

	release := e.lockApp(app.ID)
	defer release()

	// Re-read every decision under the app lock. This serializes deletion
	// cleanup with Wake, Park, and migration's app-level lifecycle writes.
	ins, err = e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return false, fmt.Errorf("sched: lifecycle reconcile: reload instance %s: %w", instanceID, err)
	}
	app, err = e.store.AppByID(ctx, ins.AppID)
	if err != nil {
		return false, fmt.Errorf("sched: lifecycle reconcile: reload app %s: %w", ins.AppID, err)
	}
	if !e.ownsApp(app) {
		return false, nil
	}

	// Account deletion takes precedence when both parent rows are being
	// removed. That preserves the account-deletion terminal state expected by
	// the grace-period hard-delete walk.
	accountDeleting := false
	account, accountErr := state.AppResourceAccount(ctx, e.store, app)
	if accountErr != nil && !errors.Is(accountErr, state.ErrNotFound) {
		return false, fmt.Errorf("sched: lifecycle reconcile: load account %s: %w", app.AccountID, accountErr)
	}
	if accountErr == nil {
		accountDeleting = account.Status == state.AccountDeletedPending
	}
	appDeleting := app.Status == state.AppDeleted
	if !accountDeleting && !appDeleting {
		return false, nil
	}

	current := state.State(ins.State)
	if current == state.StateEvictingAccountDeleting {
		if err := e.timedDestroy(ctx, ins.NodeID, ins.ID, DestroyTimeout); err != nil {
			return false, fmt.Errorf("sched: lifecycle reconcile: destroy evicting instance %s: %w", ins.ID, err)
		}
		e.ledger.Release(ins.ID)
		e.ops.ObserveAccountLifecycleViolations(1)
		return true, nil
	}
	if !state.IsLive(ins.State) {
		return false, nil
	}

	if accountDeleting {
		if !state.CanTransition(current, state.StateEvictingAccountDeleting) {
			return false, fmt.Errorf("sched: lifecycle reconcile: illegal account-delete edge %s -> %s", current, state.StateEvictingAccountDeleting)
		}
		e.transition(ctx, ins.ID, ins.AppID, state.StateEvictingAccountDeleting)
		marked, err := e.store.InstanceByID(ctx, ins.ID)
		if err != nil {
			return false, fmt.Errorf("sched: lifecycle reconcile: verify account-delete state %s: %w", ins.ID, err)
		}
		if state.State(marked.State) != state.StateEvictingAccountDeleting {
			return false, fmt.Errorf("sched: lifecycle reconcile: account-delete state write did not stick for %s", ins.ID)
		}
		if err := e.timedDestroy(ctx, ins.NodeID, ins.ID, DestroyTimeout); err != nil {
			return false, fmt.Errorf("sched: lifecycle reconcile: destroy account-deleting instance %s: %w", ins.ID, err)
		}
		e.ledger.Release(ins.ID)
		e.ops.ObserveAccountLifecycleViolations(1)
		return true, nil
	}

	if err := e.timedDestroy(ctx, ins.NodeID, ins.ID, DestroyTimeout); err != nil {
		return false, fmt.Errorf("sched: lifecycle reconcile: destroy deleted-app instance %s: %w", ins.ID, err)
	}
	if !state.CanTransition(current, state.StateStopped) {
		return false, fmt.Errorf("sched: lifecycle reconcile: illegal app-delete edge %s -> %s", current, state.StateStopped)
	}
	e.transition(ctx, ins.ID, ins.AppID, state.StateStopped)
	stopped, err := e.store.InstanceByID(ctx, ins.ID)
	if err != nil {
		return false, fmt.Errorf("sched: lifecycle reconcile: verify stopped state %s: %w", ins.ID, err)
	}
	if state.State(stopped.State) != state.StateStopped {
		return false, fmt.Errorf("sched: lifecycle reconcile: stopped state write did not stick for %s", ins.ID)
	}
	e.ledger.Release(ins.ID)
	return true, nil
}

// ReconcileDeletedApp is the notification-side app cleanup entry point. The
// app row is soft-deleted, so ListInstancesForApp remains available even after
// DELETE /v1/apps/{slug} has returned. The per-instance method rechecks the
// app/account status under the app lock before touching a VM.
func (e *Engine) ReconcileDeletedApp(ctx context.Context, appID string) (int, error) {
	if appID == "" {
		return 0, fmt.Errorf("sched: deleted-app reconcile: empty app id")
	}
	app, err := e.store.AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) {
		// The purge already removed the app and its instance rows, so there
		// is nothing left to stop.
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("sched: deleted-app reconcile: load app %s: %w", appID, err)
	}
	if app.Status != state.AppDeleted {
		return 0, nil
	}
	if !e.ownsApp(app) {
		return 0, nil
	}
	// ADR 20261103131546: only live and account-deleting rows are acted on,
	// so a store that can reads those instead of the app's wake history.
	var instances []state.Instance
	if reader, ok := e.store.(state.AppInstancesInStatesReader); ok {
		instances, err = reader.ListAppInstancesInStates(ctx, appID, deletedAppCleanupStates())
	} else {
		instances, err = e.store.ListInstancesForApp(ctx, appID)
	}
	if err != nil {
		return 0, fmt.Errorf("sched: deleted-app reconcile: list app %s: %w", appID, err)
	}

	acted := 0
	var errs []error
	for _, candidate := range instances {
		ok, err := e.ReconcileLifecycleInstance(ctx, candidate.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("instance %s: %w", candidate.ID, err))
			continue
		}
		if ok {
			acted++
		}
	}
	return acted, errors.Join(errs...)
}

// Evict destroys a RUNNING instance under RAM pressure (spec §4.3). Unlike Park
// it does not snapshot — the next wake cold-boots (ADR-005), so the state lands
// in STOPPED rather than PARKED. Rollouts also stop replicas through it; the
// pressure paths go through EvictUnderPressure, which records why. A replica
// that froze before the lock parks with reason superseded, so it is not
// counted as a memory pressure park.
func (e *Engine) Evict(ctx context.Context, instanceID string) error {
	return e.evict(ctx, instanceID, "state_transition", "", parkReasonSuperseded)
}

// parkReasonSuperseded is the frozen_park reason when Evict, not memory
// pressure, parks a frozen instance.
const parkReasonSuperseded = "superseded"

// evict stops a running instance with a kind/reason transition, or parks a
// frozen one with parkReason.
func (e *Engine) evict(ctx context.Context, instanceID, kind, reason, parkReason string) error {
	ins, err := e.lockedInStates(ctx, instanceID, state.StateRunning, state.StateFrozen)
	if err != nil || ins == nil {
		return err
	}
	defer e.unlockApp(ins.AppID)
	if state.State(ins.State) == state.StateFrozen {
		// ADR-1151: under memory pressure frozen VMs go first. The
		// deployment's snapshot stays, so the instance parks, not stops.
		e.parkFrozenLocked(ctx, *ins, parkReason)
		return nil
	}

	// Per-call deadline (commit 1). Evict is RAM-pressure, so a wedged
	// Destroy cannot pin the reaper — the deadline frees it. Using a
	// detached context for the same reason as the Wake/Prime error
	// paths: a shutting-down reaper should still get its destroy
	// cleanup.
	if err := e.timedDestroy(ctx, ins.NodeID, instanceID, DestroyTimeout); err != nil {
		return fmt.Errorf("sched: evict: destroy %s: %w", instanceID, err)
	}
	e.ledger.Release(instanceID)
	e.transitionWithKind(ctx, instanceID, ins.AppID, state.StateStopped, kind, reason)
	if ins.Mode == string(state.InstanceModeWorker) {
		e.scheduleWorkerReconcile(ctx, ins.DeploymentID)
	}
	return nil
}

// RecycleForDiskPressure destroys a running instance whose guest writable
// filesystem reached the full threshold. The snapshot is marked stale before
// teardown so a subsequent wake cannot restore the same exhausted filesystem.
// Service replicas use the normal RUNNING→STOPPED transition, which schedules
// the existing deployment reconciler to admit a replacement.
func (e *Engine) RecycleForDiskPressure(ctx context.Context, instanceID string, usedBytes, capacityBytes int64) error {
	ins, err := e.lockedRunning(ctx, instanceID)
	if err != nil || ins == nil {
		return err
	}
	defer e.unlockApp(ins.AppID)

	// A full writable root must never be carried forward in a deployment
	// snapshot. Mark both tiers stale; plans that do not use one of the tiers
	// simply have no snapshot to update.
	for _, tier := range []string{state.SnapshotTierWarm, state.SnapshotTierInit} {
		// Every CPU platform's row (ADR-20261024225612 amendment 1).
		rows, snapErr := state.LiveSnapshotsForTier(ctx, e.store, ins.DeploymentID, tier)
		if snapErr != nil {
			continue
		}
		for _, snap := range rows {
			if markErr := e.store.MarkSnapshotStale(ctx, snap.ID); markErr != nil {
				e.log.Warn("disk pressure: mark snapshot stale", "instance", instanceID, "snap_id", snap.ID, "tier", tier, "err", markErr)
			}
		}
	}

	// Keep admission ownership until vmmd confirms teardown (ADR-470).
	destroyCtx := context.WithoutCancel(ctx)
	if err := e.timedDestroy(destroyCtx, ins.NodeID, instanceID, DestroyTimeout); err != nil {
		return fmt.Errorf("sched: disk pressure: destroy %s: %w", instanceID, err)
	}
	e.ledger.Release(instanceID)

	reason := fmt.Sprintf("disk_full used_bytes=%d capacity_bytes=%d", usedBytes, capacityBytes)
	e.transitionWithKind(ctx, instanceID, ins.AppID, state.StateStopped, "disk_full", reason)
	if ins.Mode == string(state.InstanceModeWorker) {
		e.scheduleWorkerReconcile(ctx, ins.DeploymentID)
	}
	return nil
}

// RecycleForEgressAbuse (ADR-361 decisions 6 and 9) destroys a running
// instance whose guest reached an egress abuse ceiling: at least its plan's
// ceiling of new destinations in one minute (fan-out: scanning or spraying)
// or of flows dropped against single destinations (flood). Both come from
// the platform's shared egress address. The warm snapshot is marked stale because it was
// captured after serving traffic and may carry the compromised process; the
// init snapshot predates traffic and is kept. The next request cold-starts
// or restores a clean instance, which is recycled again if the behaviour
// comes from the app itself.
//
// A repeat on the same account within the hold window escalates to the
// account abuse hold (see escalateEgressAbuse).
func (e *Engine) RecycleForEgressAbuse(ctx context.Context, instanceID string, reason EgressAbuseReason, observed, limit int64) error {
	appID, err := e.recycleForEgressAbuse(ctx, instanceID, reason, observed, limit)
	if err != nil || appID == "" {
		return err
	}
	// The app lock is released: a hold parks every app of the account,
	// including this one.
	return e.escalateEgressAbuse(ctx, appID, reason, observed, limit)
}

func (e *Engine) recycleForEgressAbuse(ctx context.Context, instanceID string, reason EgressAbuseReason, observed, limit int64) (string, error) {
	kind := "egress_" + string(reason)
	return e.recycleForAbuse(ctx, instanceID, kind, fmt.Sprintf("%s observed_per_min=%d limit=%d", kind, observed, limit), func(ins *state.Instance) {
		e.log.Warn("egress abuse: recycled instance", "instance", instanceID, "app", ins.AppID, "node", ins.NodeID,
			"signal", reason, "observed_per_min", observed, "limit", limit)
		if e.ops != nil {
			e.ops.EgressAbuseRecycled(ins.AppID, string(reason)).Inc()
		}
	})
}

// recycleForAbuse destroys a running instance for an abuse signal: it marks
// the deployment's warm snapshots stale (captured after traffic, they may
// carry the offending process; the pre-traffic init snapshot is kept),
// destroys the VM and records a STOPPED transition of the given kind.
// recycled runs after the destroy, under the app lock. It returns the app ID,
// or "" when the instance is no longer running.
func (e *Engine) recycleForAbuse(ctx context.Context, instanceID, kind, detail string, recycled func(*state.Instance)) (string, error) {
	ins, err := e.lockedRunning(ctx, instanceID)
	if err != nil || ins == nil {
		return "", err
	}
	defer e.unlockApp(ins.AppID)

	// Every CPU platform's warm row (ADR-20261024225612 amendment 1).
	if rows, snapErr := state.LiveSnapshotsForTier(ctx, e.store, ins.DeploymentID, state.SnapshotTierWarm); snapErr == nil {
		for _, snap := range rows {
			if markErr := e.store.MarkSnapshotStale(ctx, snap.ID); markErr != nil {
				e.log.Warn("abuse recycle: mark warm snapshot stale", "instance", instanceID, "kind", kind, "snap_id", snap.ID, "err", markErr)
			}
		}
	}

	if err := e.timedDestroy(context.WithoutCancel(ctx), ins.NodeID, instanceID, DestroyTimeout); err != nil {
		return "", fmt.Errorf("sched: %s: destroy %s: %w", kind, instanceID, err)
	}
	e.ledger.Release(instanceID)
	if recycled != nil {
		recycled(ins)
	}
	e.transitionWithKind(ctx, instanceID, ins.AppID, state.StateStopped, kind, detail)
	if ins.Mode == string(state.InstanceModeWorker) {
		e.scheduleWorkerReconcile(ctx, ins.DeploymentID)
	}
	return ins.AppID, nil
}

// StopInstance (M-2 / ADR-138 §Decision 1) is the engine-side
// graceful stop sequence. Distinct from Park (snapshot+park,
// preserves snapshot cache) and Evict (hard destroy, RAM
// pressure): StopInstance honours the per-app StopSignal +
// StopGracePeriod on the OCI lifecycle contract, escalates to
// SIGKILL via vmmd's SignalAndKill (commit 5) when the grace
// timer expires, and finally tears the chroot / cgroup down
// via DestroyWithExport. State lands in STOPPED (no snapshot —
// per ADR-138 worker/job instances are not snapshotted because
// their on-disk state is reconstructed on the next cold boot).
//
// Dispatch (ADR-137 §Decision 1):
//
//	mode='worker'  → SignalAndKill (SIGTERM by default, or
//	                 manifest.StopSignal) + DestroyWithExport +
//	                 transition to STOPPED. Worker idle-reaper
//	                 exempt already widened in reaper.go (this
//	                 commit).
//	mode='job'     → Same as worker (SignalAndKill + destroy).
//	                 RestartPolicy='no' is the M-2 default for
//	                 job mode, so no replacement wake is
//	                 scheduled.
//	mode='service' → SnapshotAndPark preserves the snapshot
//	                 cache (a service replica's snapshot is
//	                 shared with the desired-replica wake path).
//	                 If the deployment's running count has
//	                 dropped below desired, schedule a
//	                 replacement wake so the replica set
//	                 converges.
//	mode='request' (default) → SnapshotAndPark (existing path).
//
// The mode-aware dispatch lives here, NOT in vmmd, because the
// replica-counting logic (decrement on transition + trigger
// replacement wake for service) requires the engine's app lock
// and the deployment state machine. vmmd is stateless about
// app-level shape — it only knows about per-instance lifecycles.
//
// Returns the captured exit code + killSignalSent so callers
// (the vmmdgrpc StopInstance path or the cron shutdown trigger)
// can stamp an audit row with lifecycle_failure_reason.
func (e *Engine) StopInstance(ctx context.Context, instanceID string, opts StopOptions) (StopOutcome, error) {
	const op = "StopInstance"
	ins, err := e.lockedRunning(ctx, instanceID)
	if err != nil || ins == nil {
		return StopOutcome{}, err
	}
	defer e.unlockApp(ins.AppID)

	mode := state.InstanceMode(ins.Mode)
	switch mode {
	case state.InstanceModeFork:
		// ADR-732: a fork holds a copy of production memory. It is
		// destroyed, never snapshotted or parked, and never replaced.
		return StopOutcome{}, e.destroyFork(ctx, *ins)
	case state.InstanceModeWorker, state.InstanceModeJob:
		// Signal-grace-SIGKILL sequence (ADR-138 §Decision 1).
		// signal=0 → manifest.StopSignal (defaulting to SIGTERM);
		// graceSeconds comes from opts.GraceSeconds, or manifest.StopGracePeriodS
		// (capped at the per-plan tier), defaulting to 30.
		signal := syscall.Signal(opts.Signal)
		grace := opts.GraceSeconds
		if signal == 0 || grace <= 0 {
			if app, aerr := state.AppForInstance(ctx, e.store, *ins); aerr == nil {
				if signal == 0 {
					signal = parseStopSignal(app.Manifest.StopSignal)
				}
				if grace <= 0 && app.Manifest.StopGracePeriodS > 0 {
					grace = int32(app.Manifest.StopGracePeriodS)
				}
			}
		}
		if signal == 0 {
			signal = syscall.SIGTERM
		}
		if grace <= 0 {
			grace = 30
		}
		deadline := time.Now().Add(time.Duration(grace) * time.Second)
		drainOutcome := "failed"
		if mode == state.InstanceModeWorker {
			e.auditWorkerDrain(ctx, *ins, deadline, "draining")
			defer func() { e.auditWorkerDrain(ctx, *ins, deadline, drainOutcome) }()
		}
		out, serr := e.vmm.StopInstanceOnNode(ctx, ins.NodeID, instanceID, int32(signal), grace)
		if serr != nil {
			e.log.Warn("sched: stop instance signal-grace failed; falling through to destroy",
				"op", op, "instance", instanceID, "err", serr)
		}
		// Detached destroy: the caller's ctx may have been
		// cancelled (e.g. a process-group shutdown), but the
		// invariant §6.2-4/5 cleanup still owes us a
		// chroot/cgroup release.
		destroyCtx := context.WithoutCancel(ctx)
		if derr := e.timedDestroy(destroyCtx, ins.NodeID, instanceID, DestroyTimeout); derr != nil {
			return StopOutcome{}, fmt.Errorf("sched: stop instance destroy %s: %w", instanceID, derr)
		}
		e.ledger.Release(instanceID)
		e.transition(ctx, instanceID, ins.AppID, state.StateStopped)
		// Worker/job: NO replacement wake. RestartPolicy='no'
		// for job mode (M-2 default); RestartPolicy='always'
		// for worker mode causes the supervisor (commit 7) to
		// re-exec the workload inside the same VM — the
		// instance row stays RUNNING, only the inner child
		// restarts. The engine does not schedule a new
		// instance for either mode; the workload's contract
		// owns its own resurrection.
		//
		// Guard out == nil: vmmd RPC failure returns (nil, err).
		// Without this guard the deref on out.ExitCode below
		// would panic, schedd would crash, and the orphaned
		// STOPPED row would never get reaped (netns/chroot/
		// cgroup leak).
		outcome := StopOutcome{
			Instance:        instanceID,
			Mode:            string(mode),
			LifecycleReason: LifecycleReasonCleanExit,
		}
		if serr == nil && out != nil {
			drainOutcome = "completed"
		}
		if out != nil {
			outcome.ExitCode = out.ExitCode
			outcome.KillSignalSent = out.KillSignalSent
			if out.KillSignalSent {
				drainOutcome = "timed_out"
				outcome.LifecycleReason = LifecycleReasonDrainTimeout
			}
		}
		return outcome, nil
	case state.InstanceModeService:
		// Service replicas converge to desired. snapshotAndPark
		// preserves the snapshot cache the desired-replica wake
		// path reads; after the park, count live service
		// instances vs desired and schedule a replacement wake
		// if we're under.
		if err := e.snapshotAndPark(ctx, *ins); err != nil {
			return StopOutcome{}, fmt.Errorf("sched: stop service instance park %s: %w", instanceID, err)
		}
		// Converge: if running count < desired, schedule a
		// replacement wake. Best-effort — a failed wake is
		// observed at the next admission tick. The async
		// pattern matches Engine.Wake's own deferred-wake
		// behaviour.
		e.scheduleServiceReconcile(ctx, ins.DeploymentID)
		return StopOutcome{
			Instance:        instanceID,
			Mode:            string(mode),
			LifecycleReason: LifecycleReasonCleanExit,
		}, nil
	default:
		// mode='request', 'mirror', or unknown (the mirror path
		// is unreachable — mirror VM lifecycle is owned by the
		// mirror goroutine which calls ParkInstance, but we
		// route here for consistency).
		if err := e.snapshotAndPark(ctx, *ins); err != nil {
			return StopOutcome{}, fmt.Errorf("sched: stop instance park %s: %w", instanceID, err)
		}
		return StopOutcome{
			Instance:        instanceID,
			Mode:            string(mode),
			LifecycleReason: LifecycleReasonCleanExit,
		}, nil
	}
}

// StopOptions is the input shape for Engine.StopInstance.
// Signal is a POSIX signal number (0 = use manifest.StopSignal,
// defaulting to SIGTERM). GraceSeconds is the upper bound on
// clean-shutdown wait in seconds (0 = immediate SIGKILL, the
// legacy Destroy shape — distinct semantics from the snapshot
// path).
type StopOptions struct {
	Signal       int32
	GraceSeconds int32
}

// StopOutcome is the engine-side result of Engine.StopInstance.
// ExitCode + KillSignalSent are surfaced from vmmd's
// SignalAndKill for the worker/job dispatch path; the request /
// service / mirror path leaves both at zero (snapshotAndPark
// doesn't capture an exit code). LifecycleReason is the
// engine-side aggregation — clean_exit or drain_timeout after a forced kill.
type StopOutcome struct {
	Instance        string
	Mode            string
	ExitCode        int32
	KillSignalSent  bool
	LifecycleReason LifecycleReason
}

// LifecycleReason is the engine-side reason code for a StopInstance
// transition. A worker/job killed after its grace window reports drain_timeout;
// successful graceful exits and request/service parking report clean_exit.
type LifecycleReason string

const (
	// LifecycleReasonCleanExit is the success path: the
	// workload exited cleanly within the grace window
	// (worker/job) or snapshotAndPark succeeded (request/
	// service).
	LifecycleReasonCleanExit    LifecycleReason = "clean_exit"
	LifecycleReasonDrainTimeout LifecycleReason = "drain_timeout"
)

// lockedRunning loads an instance, takes its app lock, and returns it only if it
// is still RUNNING under the lock. A (nil, nil) return means "not RUNNING, skip"
// and the app lock has already been released. On a real error the lock is not
// held. Callers that get a non-nil instance own the lock and must unlockApp.
func (e *Engine) lockedRunning(ctx context.Context, instanceID string) (*state.Instance, error) {
	return e.lockedInStates(ctx, instanceID, state.StateRunning)
}

// lockedParkable is the Park-specific sibling of lockedRunning. Warm-pool
// instances are paused but still resident, so Park must be able to reclaim
// them without pretending they are serving RUNNING VMs.
func (e *Engine) lockedParkable(ctx context.Context, instanceID string) (*state.Instance, error) {
	return e.lockedInStates(ctx, instanceID, state.StateRunning, state.StateWarm, state.StateFrozen)
}

func (e *Engine) lockedInStates(ctx context.Context, instanceID string, allowed ...state.State) (*state.Instance, error) {
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("sched: load instance %s: %w", instanceID, err)
	}
	e.lockApp(ins.AppID)
	fresh, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		e.unlockApp(ins.AppID)
		return nil, fmt.Errorf("sched: reload instance %s: %w", instanceID, err)
	}
	allowedState := false
	for _, candidate := range allowed {
		if fresh.State == string(candidate) {
			allowedState = true
			break
		}
	}
	if !allowedState {
		e.unlockApp(ins.AppID)
		return nil, nil
	}
	return &fresh, nil
}

// ReportActivity persists a batch of last_request_at touches from the gateway
// (spec §4.1, ADR-018). schedd is the sole writer to instances, so the gateway
// hands it the batch instead of writing directly.
//
// ADR-098 C9: the gateway's per-instance cache (Target.RequestCount)
// ships the per-instance request_count delta on the same touch
// batch. The engine flushes both last_request_at and the delta
// atomically via TouchInstancesWithRequestDelta. The delta is
// additive ("request_count = request_count + delta") so a
// re-delivered batch is idempotent on Phase-4-loser re-applies.
//
// Why piggyback on ReportActivity rather than spin a separate
// 250ms goroutine:
//   - The gateway already batches touches every 1–2s (per
//     gateway's own batched timer); a per-instance delta on the
//     same touch turns the writer into a one-round-trip UPDATE
//     instead of N per-instance ORMs.
//   - The "batched on the gateway" cadence is the load-bearing
//     amortization: the same gateway-side timer that absorbs
//     last_request_at noise also absorbs request_count noise.
//   - Production test (issue #543, framework_ready_at) uses the
//     same pattern: stateful stamp piggybacked on a batched RW
//     rather than a hot-loop per-instance ORM.
//
// Metric: schedd_instance_request_count_flushed_delta_total is
// bumped with the post-flush delta count, tagged by outcome
// (success / dropped-or-error). Dropped flushes are visible on
// the §12 dashboard.
func (e *Engine) ReportActivity(ctx context.Context, touches []state.InstanceTouch) (int, error) {
	// Pre-filter: touches with RequestDelta == 0 fall back to the
	// legacy last_request_at-only path. The split keeps the
	// existing ORM narrow for the case where the gateway's
	// per-instance cache is fresh (no incremental delta yet).
	needDelta := false
	for _, t := range touches {
		if t.RequestDelta != 0 {
			needDelta = true
			break
		}
	}
	if !needDelta {
		return e.store.TouchInstancesLastSeen(ctx, touches)
	}
	n, err := e.store.TouchInstancesWithRequestDelta(ctx, touches)
	return n, err
}

// SeedLedger rebuilds the admission ledger from live instance rows at startup so
// the RAM/concurrency accounting survives a schedd restart (spec §4.3). Called
// once by cmd/schedd before the loop starts serving.
//
// Per-node accounting (issue #97 / ADR-025 axis 3): each instance row
// carries its compute_node.id (PR #112). SeedLedger threads that into
// the Admit request so the per-node resident counter on every node is
// rebuilt correctly. A row whose node_id is empty (pre-#97 fixture)
// falls back to the default-local node id so legacy tests still
// rebuild.
func (e *Engine) SeedLedger(ctx context.Context) error {
	apps, err := e.store.ListAllApps(ctx)
	if err != nil {
		return fmt.Errorf("sched: seed ledger: list apps: %w", err)
	}
	startupCPUBoosts, err := e.store.ListActiveInstanceStartupCPUBoosts(ctx, time.Now())
	if err != nil {
		return fmt.Errorf("sched: seed ledger: list active startup CPU boosts: %w", err)
	}
	// Per-node ceiling cache so we don't fire a ComputeNodeByID
	// per instance row (PR scale-out readiness #4, this would
	// otherwise be O(instances × nodes) on a busy fleet). The
	// map is local to SeedLedger — once the daemon's loop is
	// running, choosePlacementLocked reloads from the store on
	// every wake so a node row edited at runtime is picked up
	// the next time the chooser runs.
	ceilings := map[string]int{}
	budgets := map[string]int{}
	cpuBudgets := map[string]int{}
	loadCeiling := func(ctx context.Context, nodeID string) int {
		if c, ok := ceilings[nodeID]; ok {
			return c
		}
		n, err := e.store.ComputeNodeByID(ctx, nodeID)
		if err != nil || n.AdmissionCeilingMB <= 0 {
			ceilings[nodeID] = 0
			return 0
		}
		ceilings[nodeID] = n.AdmissionCeilingMB
		return n.AdmissionCeilingMB
	}
	// Tier A2: per-node vCPU budget, paralleling loadCeiling.
	// Missing rows / zero budgets cache as 0; the Admit path
	// falls back to api.VCPUSlots when VCPUBudget<=0, so a
	// fresh deployment with no compute_nodes row degrades
	// gracefully to the legacy single-box posture.
	loadVCPUBudget := func(ctx context.Context, nodeID string) int {
		if b, ok := budgets[nodeID]; ok {
			return b
		}
		n, err := e.store.ComputeNodeByID(ctx, nodeID)
		if err != nil || n.VCPUBudget <= 0 {
			budgets[nodeID] = 0
			return 0
		}
		budgets[nodeID] = n.VCPUBudget
		return n.VCPUBudget
	}
	loadCPUBudgetMillicores := func(ctx context.Context, nodeID string) int {
		if b, ok := cpuBudgets[nodeID]; ok {
			return b
		}
		n, err := e.store.ComputeNodeByID(ctx, nodeID)
		if err != nil {
			cpuBudgets[nodeID] = 0
			return 0
		}
		budget := int(cpuBudgetMillicores(n))
		cpuBudgets[nodeID] = budget
		return budget
	}
	for _, app := range apps {
		if !e.ownsApp(app) {
			continue
		}
		acct, err := state.AppResourceAccount(ctx, e.store, app)
		if err != nil {
			continue
		}
		if _, ok := api.LimitsFor(acct.Plan); !ok {
			continue
		}
		instances, err := e.liveInstancesForApp(ctx, app.ID)
		if err != nil {
			continue
		}
		deploymentPolicies := make(map[string]ledgerDeploymentPolicy)
		for _, ins := range instances {
			if !state.State(ins.State).CountsForRAM() {
				continue
			}
			policy, found := deploymentPolicies[ins.DeploymentID]
			if !found {
				policy, err = e.seedLedgerDeploymentPolicy(ctx, app, ins.DeploymentID)
				if err != nil {
					return fmt.Errorf("sched: seed ledger: deployment policy: %w", err)
				}
				deploymentPolicies[ins.DeploymentID] = policy
			}
			nodeID := ins.NodeID
			if nodeID == "" {
				nodeID = e.defaultLocalNodeID
			}
			kind := KindWake
			if state.State(ins.State) == state.StateWarm {
				// Warm rows are resident capacity but not serving
				// concurrency. Rebuild the same reservation shape used by
				// the warm-pool reconciler so a schedd restart cannot lose
				// their RAM accounting or count them toward max_concurrency.
				kind = KindWarmPool
			}
			if state.State(ins.State) == state.StateFrozen {
				// A frozen VM books its measured memory; until the next
				// sample the floor stands in for it (ADR-1151).
				kind = KindFrozen
			} else if state.IsFork(ins.Mode) {
				// ADR-732: a fork keeps its RAM reservation across a
				// restart but must never be rebuilt as serving
				// concurrency (invariant 1).
				kind = KindFork
			} else if state.IsRefresh(ins.Mode) {
				// ADR-20261106214916: a snapshot refresh admits as a
				// prime, so a restart re-books its RAM without a serving
				// slot.
				kind = KindSnapshotPrime
			}
			request := Request{
				Instance: ins.ID, AppID: app.ID, DeploymentID: ins.DeploymentID, EnvironmentKey: policy.environmentKey, Plan: acct.Plan,
				ProductionEnvironment: policy.production,
				RAMMB:                 ins.RAMMB, VCPU: appVCPUs(policy.app), CPUMillicores: appCPUBookingMillicores(policy.app), MaxConcurrency: policy.app.MaxConcurrency,
				// Recovery must account for all already-resident serving rows,
				// including overlap and capacity above a subsequently lowered cap.
				// This does not authorize new capacity: the rows are already
				// resident, and the reconstructed count blocks normal admits.
				AllowConcurrencyOverlap:  true,
				AllowConcurrencyRecovery: true,
				NodeID:                   nodeID,
				NodeCeilingMB:            loadCeiling(ctx, nodeID),
				VCPUBudget:               loadVCPUBudget(ctx, nodeID),
				CPUBudgetMillicores:      loadCPUBudgetMillicores(ctx, nodeID),
				AllowResidentRecovery:    true,
				Kind:                     kind,
				FrozenChargeMB:           api.MeasuredChargeFloorMB,
			}
			// Preserve resident accounting even if scope recovery fails. Unknown
			// scope cannot authorize an automatic rollout allowance.
			request.DeploymentScope = "__unknown__"
			if dep, depErr := e.store.DeploymentByID(ctx, ins.DeploymentID); depErr == nil && dep.AppID == app.ID {
				request.DeploymentScope = dep.Scope
			}

			if until, ok := startupCPUBoosts[ins.ID]; ok {
				request.CPUStartupBoostMillicores = startupCPUBoostQuota(request.CPUMillicores)
				request.CPUStartupBoostUntil = until
			}
			if err := e.ledger.Admit(request); err != nil {
				e.log.Warn("seed ledger: admit", "instance", ins.ID, "err", err)
				continue
			}
			// SNAPSHOTTING is resident but no longer counts toward concurrency.
			if state.State(ins.State) == state.StateSnapshotting {
				e.ledger.BeginSnapshot(ins.ID)
			}
		}
	}
	return e.seedFinancialPreviewCommandLedger(ctx, apps)
}

// vmstateHostPathFor returns the deterministic host path the single-box
// vmstate file lives at — the same value the legacy `caller-supplied
// VMStatePath` used to be. We reconstruct it on every wake (not just
// on park) so fcvm.Snapshot.Usable() continues to hold when vmmd's
// VMStateStorageKey is empty (default-local branch). #121 / ADR-025
// axis 2 slice 4; closes the cold-boot-regression that surfaced
// during the #121 exploration (wake had been sending empty
// VMStatePath since migration 23 dropped snapshots.path).
func (e *Engine) vmstateHostPathFor(depID string) string {
	return SnapDir() + "/" + depID + "/vmstate"
}

// vmstateStorageKeyFor returns the canonical StorageBackend key the
// vmstate blob is published under, or "" when this node should
// continue using the host-path legacy layout (default-local).
//
// The branch discriminator is the node identity, NOT the
// StorageBackend's nilness: production cmd/vmmd always wires a
// non-nil StorageBackend (cmd/vmmd/main.go:126-148), so a
// `v.storage != nil` style guard would falsely route default-local
// through the local backend and break the host-path behaviour the
// engine relies on. #121 / ADR-025 axis 2 slice 4.
//
// Empty result for default-local means vmmd's
// `spec.VMStateStorageKey == ""` branch lands on the legacy
// `moveOut(spec.VMStatePath)` path. Populated result for remote
// nodes means vmmd publishes via `storage.Put` at the canonical
// snap/<dep>/vmstate key the OCI driver already understands
// (pkg/storage/oci.go:272-280). defaultLocalNodeID is resolved at
// engine construction (see NewEngine + defaultLocalNodeID lookup)
// so the identity check here is a stable UUID compare rather than
// a string match against the synthetic row's name.
func (e *Engine) vmstateStorageKeyFor(nodeID, depID string) string {
	if nodeID == "" {
		// Defensive: an empty nodeID here is a misroute, not default-local
		// (those have a real UUID resolved at construction). Falling
		// through to "" routes the wake to vmmd's legacy host-path
		// branch, which preserves single-box semantics but masks the
		// upstream bug. Surfacing a Warn here so dev / staging catches
		// placement decisions that omit node_id at the source.
		if e.log != nil {
			e.log.Warn("engine: vmstateStorageKeyFor called with empty nodeID; routing to host-path fallback",
				"deployment_id", depID)
		}
		return ""
	}
	if nodeID == e.defaultLocalNodeID {
		return ""
	}
	return state.SnapVMStateKey(depID)
}

// snapshotAndPark is the unlocked park core (caller holds the app lock; the
// capture of a refresh instance releases it and takes it back). It
// walks RUNNING → SNAPSHOTTING → PARKED, writing the snapshot blob via vmmd and
// emitting snapshot_written for imaged to record the row.
func (e *Engine) snapshotAndPark(ctx context.Context, ins state.Instance) error {
	return e.snapshotAndParkMode(ctx, ins, true)
}

// Prime must publish a capture from this readiness attempt, even when an
// earlier snapshot of the same deployment remains usable. Reusing that older
// row would suppress snapshot_written and leave a rollback in snapshot_prepare.
func (e *Engine) snapshotAndParkPrime(ctx context.Context, ins state.Instance) error {
	return e.snapshotAndParkMode(ctx, ins, false)
}

func (e *Engine) snapshotAndParkMode(ctx context.Context, ins state.Instance, allowReuse bool) (retErr error) {
	if state.IsFork(ins.Mode) {
		// ADR-732: the single choke point for every park caller. A fork
		// holds a copy of production memory and must never become a
		// capture another wake could restore; it is destroyed instead.
		return e.destroyFork(ctx, ins)
	}
	if barrier, ok := e.store.(state.ExclusiveSnapshotStore); ok {
		if err := barrier.BeginExclusiveSnapshot(ctx, ins.ID); err != nil {
			return fmt.Errorf("sched: park: exclusive operation owns or is capturing this instance: %w", err)
		}
		defer func() {
			endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := barrier.EndExclusiveSnapshot(endCtx, ins.ID); err != nil {
				e.log.Error("sched: park: release exclusive snapshot barrier", "instance", ins.ID, "err", err)
			}
		}()
	}
	// Issue #667 / ADR-078 — waitUntil drain watchdog. If the instance
	// has active waitUntil tasks (ins.TailCount > 0), the runner is
	// still draining them in-process after the response was flushed.
	// The reaper gate (pkg/sched/reaper.go) keeps the reaper from
	// picking this instance up while TailCount > 0, but a hard park
	// caller (eviction, manual park, ParkNow) can still land here.
	// We give the runner ParkTailDrainTimeoutSeconds (5 s — equal to
	// the Free plan's TailTimeoutS floor so the watchdog is always
	// shorter than the longest per-plan timeout) to drain the tail
	// before the watchdog force-parks. On the watchdog path we emit
	// `wake.tail_failed{reason=forced_at_park}` per unfinished tail
	// and an audit row keyed by "tail_count_force_park" so an
	// operator can spot a host-side drain stall.
	//
	// We poll the SQL tail_count via the store interface rather than
	// a channel because vmmd is the canonical owner of the per-task
	// 0x04 DGRAM fan-in and the SQL tail_count is the cross-host
	// truth. Polling at 200 ms keeps the read load on PG bounded
	// even at fleet scale (60 nodes × 16 instances × 5 Hz = 4 800
	// SELECT/s of TAIL_COUNT — negligible next to the meterd cron).
	if ins.TailCount > 0 {
		deadline := time.Now().Add(time.Duration(api.ParkTailDrainTimeoutSeconds) * time.Second)
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if time.Now().After(deadline) {
				// Watchdog fired. Re-read the live tail_count from
				// the store rather than relying on the in-memory
				// ins.TailCount snapshot taken at function entry:
				// a fresh tail registered between the entry read
				// and the deadline (e.g. a second request arri­ved
				// while we polled) MUST be counted, otherwise those
				// tasks are silently lost when the runner exits
				// after the watchdog force-parks. The fresh read
				// also covers the symmetrical case where terminal
				// receipts drained the counter past the stale
				// snapshot — we emit exactly the live unfinished
				// count and decrement by exactly that much.
				liveCount, liveErr := e.store.GetInstanceTailCount(ctx, ins.ID)
				n := int64(ins.TailCount)
				if liveErr == nil && liveCount > 0 {
					n = int64(liveCount)
				}
				// Log the stall so an operator can correlate with
				// the runner's tail-host log lines.
				e.log.Warn("snapshotAndPark: tail drain watchdog fired",
					"instance", ins.ID,
					"ins_tail_count", ins.TailCount,
					"live_tail_count", n,
					"watchdog_seconds", api.ParkTailDrainTimeoutSeconds)
				// Emit one forced-at-park audit row per unfinished tail
				// (best-effort: bails out on context cancel). The event
				// warehouse dedupes on (instance_id, wake_id, kind) so a
				// late DGRAM that lands after the row is harmless.
				for i := int64(0); i < n; i++ {
					if e.events != nil {
						e.events.Emit(ctx, events.TailFailed{
							EmitAt:     time.Now().UTC(),
							AppID:      ins.AppID,
							InstanceID: ins.ID,
							Reason:     "forced_at_park",
						})
					}
				}
				// Floor tail_count at 0 before transitioning so the
				// wake.row + the next meterd tick are consistent.
				_ = e.store.DecrementInstanceTailCount(ctx, ins.ID, int32(n))
				break
			}
			// Read the fresh tail_count from the store. The pgstore
			// implementation is a single SELECT … FROM instances
			// WHERE id = $1 — no row lock, no contention with the
			// vmmd BumpInstanceTailCount path.
			cur, err := e.store.GetInstanceTailCount(ctx, ins.ID)
			if err != nil {
				// Best-effort: a transient store error means we
				// cannot make the "drained" decision, so we let
				// the watchdog decide on the next loop.
				e.log.Warn("snapshotAndPark: tail count read",
					"instance", ins.ID, "err", err)
			} else if cur == 0 {
				break
			}
			// Sleep 200 ms. Select on the context as well so a
			// caller-cancel propagates promptly.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
	}

	// The app's resource shape can change while this VM is still running.
	// Snapshots are Firecracker machine-state artifacts, so publishing the
	// old VM after a RAM change would create a row that cannot safely restore
	// with the app's current machine configuration. Retire the old VM instead;
	// the next request cold-boots the current shape and produces a compatible
	// snapshot on its next park.
	app, dep, err := appForInstanceAndDeployment(ctx, e.store, ins)
	if err != nil {
		// A deleted environment tombstones its deployments before its VMs
		// finish retiring. Such a VM must never publish into a recreated
		// environment with the same slug. Only a confirmed tombstone permits
		// this path; an unavailable policy still returns the original error.
		if errors.Is(err, state.ErrConflict) {
			deployment, readErr := e.store.DeploymentByID(ctx, ins.DeploymentID)
			if readErr == nil && deployment.AppID == ins.AppID && deployment.DeletedAt != nil {
				if destroyErr := e.timedDestroy(context.WithoutCancel(ctx), ins.NodeID, ins.ID, DestroyTimeout); destroyErr != nil {
					return fmt.Errorf("sched: park: destroy deleted-environment instance %s: %w", ins.ID, destroyErr)
				}
				e.ledger.Release(ins.ID)
				e.transitionWithKind(ctx, ins.ID, ins.AppID, state.StateStopped, "park_environment_deleted", "environment_deleted")
				return nil
			}
		}
		return fmt.Errorf("sched: park: load deployment app shape: %w", err)
	}
	app = withBuiltLifecycle(app, dep)
	frozenFunction := functionlifetime.NativeQualificationBuild && app.Type == "function" && (app.Runtime == "node22" || app.Runtime == "node24")
	if frozenFunction {
		undoFreeze, err := e.freezeFunctionForPark(ctx, ins)
		if err != nil {
			return err
		}
		defer func() {
			if retErr != nil {
				undoFreeze()
			}
		}()
	}
	if app.RAMMB != ins.RAMMB {
		e.log.Info("sched: park: discard instance after RAM change",
			"instance", ins.ID,
			"instance_ram_mb", ins.RAMMB,
			"app_ram_mb", app.RAMMB)
		// An uncertain destroy keeps the row and its reservation: the VM may
		// still hold its memory, and the next park retries (ADR
		// 20261101091815), as the ephemeral-secret discard below does.
		if err := e.timedDestroy(context.WithoutCancel(ctx), ins.NodeID, ins.ID, DestroyTimeout); err != nil {
			return fmt.Errorf("sched: park: destroy RAM-incompatible instance %s: %w", ins.ID, err)
		}
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, ins.AppID, state.StateStopped, "park_resource_mismatch", "ram_changed")
		return nil
	}
	// Issue #3360: the same retire-instead-of-capture rule applies when the
	// app's secrets or environment changed after this process started.
	if e.runtimeConfigStale(ctx, ins) {
		e.log.Info("sched: park: discard instance after runtime config change", "instance", ins.ID, "app", ins.AppID)
		if err := e.timedDestroy(context.WithoutCancel(ctx), ins.NodeID, ins.ID, DestroyTimeout); err != nil {
			return fmt.Errorf("sched: park: destroy runtime-config-stale instance %s: %w", ins.ID, err)
		}
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, ins.AppID, state.StateStopped, "park_runtime_config_changed", "runtime_config_changed")
		return nil
	}
	ephemeral, err := e.hasEphemeralSecretForInstance(ctx, ins, app)
	if err != nil {
		return fmt.Errorf("sched: park: inspect secret snapshot policy: %w", err)
	}
	if ephemeral {
		e.log.Info("sched: park: destroy instance with ephemeral secrets", "instance", ins.ID, "app", ins.AppID)
		if destroyErr := e.vmm.Destroy(ctx, ins.NodeID, ins.ID); destroyErr != nil {
			return fmt.Errorf("sched: park: destroy ephemeral-secret instance %s: %w", ins.ID, destroyErr)
		}
		if !allowReuse && state.HasSnapshotPrimeAttempt(ctx) {
			payload := deploymentReadyPayload(ins.DeploymentID, executionModeForApp(app), ins.ID, "ephemeral_secret")
			if err := e.completePrimeHandoff(ctx, ins, state.StateStopped, db.NotifyDeploymentReady, payload); err != nil {
				return err
			}
			return e.sendPrimeHandoff(ctx, ins.DeploymentID, db.NotifyDeploymentReady, payload)
		}
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, ins.AppID, state.StateStopped, "park_ephemeral_secret", "ephemeral_secret")
		if !allowReuse {
			// Prime normally activates request/service deployments through the
			// init snapshot notification. An ephemeral secret forbids that first
			// snapshot too, so hand the successful boot proof to imaged instead.
			if err := e.emitDeploymentReady(ctx, ins.DeploymentID, executionModeForApp(app), ins.ID, "ephemeral_secret"); err != nil {
				return err
			}
		}
		return nil
	}

	// ADR-20261115113000: with no init snapshot to reuse on this node, the
	// capture below would hold what this instance's requests left in memory.
	// Retire it and let the refresher capture a fresh, primed boot instead.
	// A managed cache's memory is its data: capture it, never reuse or discard.
	keepMemory := allowReuse && e.keepsMemoryAtPark(ctx, ins.AppID)
	if allowReuse && !keepMemory && e.parkNeedsCleanRecapture(ctx, ins, app,
		app.Manifest.Profiling != nil && app.Manifest.Profiling.Enabled, frozenFunction) {
		return e.parkForCleanRecapture(ctx, ins)
	}

	if !allowReuse && !frozenFunction {
		// ADR-20261114153000: the deployment's first init snapshot holds
		// code paths that already ran once. Never fails the capture.
		e.primeInitSnapshot(ctx, ins, dep, app)
	}

	storageKey := state.SnapshotCaptureMemKey(ins.DeploymentID, state.SnapshotTierInit, uuid.NewString())
	vmstateKey := state.SnapshotVMStateKey(state.Snapshot{StorageKey: storageKey})
	vmstate := filepath.Join(SnapDir(), strings.TrimPrefix(vmstateKey, "snap/"))
	vmstateStorageKey := vmstateKey

	// issue #470 / PR A / ADR-070 — warm capture runs FIRST, while
	// the VM is still live (RUNNING). The init tier's trailing Kill
	// in vmm.Snapshot would otherwise destroy the VM the warm tier
	// is trying to snapshot. Reordering also matches §6.3's warm-wake
	// budget semantic: the runner is alive across the pause window
	// and only the init tier's trailing Kill ends the customer-
	// visible lifetime.
	//
	// capturedWarm returns (info, err). On error the helper has
	// already Destroyed the VM and transitioned the row to STOPPED
	// (the state machine forbids PARKED→STOPPED, so the warm
	// failure must land BEFORE the PARKED transition).
	var warmInfo SnapshotBytes
	var warmErr error
	warmInfo, warmErr = e.captureWarmSnapshotLocked(ctx, ins, app)
	if warmErr != nil {
		// Init blob on disk is orphaned — the next wake cold-boots
		// (ADR-005) and PR C's GC sweep evicts the orphaned init row.
		e.log.Warn("sched: capture warm snapshot failed", "instance", ins.ID, "err", warmErr)
		return warmErr
	}
	_ = warmInfo
	if warmInfo.MemBytes > 0 {
		// Shared-storage publication can take seconds. The warm capture
		// resumes the guest immediately after Firecracker creates its local
		// files, so keep the row routable during that upload and abandon
		// this park if fresh traffic arrived in the meantime.
		fresh, freshErr := e.store.InstanceByID(ctx, ins.ID)
		if freshErr != nil {
			return fmt.Errorf("sched: park: refresh after warm capture: %w", freshErr)
		}
		if fresh.State != string(state.StateRunning) {
			return nil
		}
		if fresh.LastRequestAt.After(ins.LastRequestAt) || fresh.RequestCount > ins.RequestCount {
			e.log.Info("sched: park: fresh activity canceled park after warm capture",
				"instance", ins.ID,
				"request_count_before", ins.RequestCount,
				"request_count_after", fresh.RequestCount)
			return nil
		}
		ins = fresh
		if frozenFunction {
			// Warm recovery reopens ordinary execution. Establish idle
			// admission again before the reuse/destroy or terminal capture
			// shortcut; a racing Begin must keep its VM and capacity.
			if _, err := e.freezeFunctionForPark(ctx, ins); err != nil {
				return err
			}
		}
	}

	e.ledger.BeginSnapshot(ins.ID) // drops concurrency, keeps RAM (§6.2-1 excludes snapshotting)
	// Stamp parked_at only once terminal capture starts. Warm publication
	// above keeps the resumed guest routable and is canceled by activity.
	now := time.Now()
	if err := e.store.UpdateInstanceStateWithTimestamp(ctx, ins.ID, string(state.StateSnapshotting), now); err != nil {
		return fmt.Errorf("snapshotAndPark: enter snapshotting: %w", err)
	}
	e.emitInstanceChanged(ctx, ins.ID, ins.AppID, state.StateSnapshotting, ins.WakeID)
	if e.events != nil {
		e.events.Emit(ctx, events.ParkStarted{
			EmitAt:       now.UTC(),
			WakeID:       ins.WakeID,
			AppID:        ins.AppID,
			DeploymentID: ins.DeploymentID,
			InstanceID:   ins.ID,
			NodeID:       ins.NodeID,
			StartedAt:    now.UTC(),
		})
	}

	// The capture publishes the guest's memory and its private drive, a
	// clone of the app layer (SnapshotCaptureBudget).
	snapBudget := SnapshotCaptureBudget(ins.RAMMB, dep.RootfsBytes)
	snapCtx, snapCancel := context.WithTimeout(ctx, snapBudget)
	snapStart := time.Now()
	var b SnapshotBytes
	var reused *state.Snapshot
	// A profiled process must acknowledge its current collection checkpoint
	// before terminal capture. Reusing an older snapshot bypasses that handshake
	// and loses the process state needed to qualify park/restore (ADR-824).
	profilingEnabled := app.Manifest.Profiling != nil && app.Manifest.Profiling.Enabled
	beforeCheckpoint := app.Manifest.BeforeCheckpoint != nil || profilingEnabled || frozenFunction
	// ADR-20261115113000 amendment 2026-12-22: a platform refresh captures
	// without the app lock, so a customer's wake never waits for its upload.
	unlocked := !allowReuse && state.IsRefresh(ins.Mode)
	if unlocked {
		e.unlockApp(ins.AppID)
	}
	if allowReuse && !profilingEnabled && !keepMemory {
		b, reused, err = e.captureInitOrReuse(snapCtx, ins, vmstate, storageKey, vmstateStorageKey, beforeCheckpoint)
	} else {
		b, err = e.captureSnapshotWithStandards(snapCtx, ins, vmstate, storageKey, vmstateStorageKey, beforeCheckpoint, "park")
	}
	if reused != nil {
		storageKey = reused.StorageKey
	}
	if captureBudgetExpired(ctx, snapCtx, err) {
		err = &snapshotCaptureTimeoutError{budget: snapBudget, err: err}
	}
	snapCancel()
	snapDuration := time.Since(snapStart)
	if unlocked {
		e.lockApp(ins.AppID)
		if ownErr := e.refreshCaptureStillOwned(ctx, ins.ID); ownErr != nil {
			return errors.Join(ownErr, err)
		}
	}
	site := wire.InitSnapshotSitePark
	if !allowReuse {
		site = wire.InitSnapshotSitePrime
	}
	outcome := wire.InitSnapshotOutcomeCaptured
	if reused != nil {
		outcome = wire.InitSnapshotOutcomeReused
		if err != nil {
			outcome = wire.InitSnapshotOutcomeReuseCleanupFailed
		}
	} else if err != nil {
		outcome = wire.InitSnapshotOutcomeSnapshotFailed
		if problem := api.AsProblem(err); problem != nil && problem.Code == api.CodeBeforeCheckpointFailed {
			outcome = wire.InitSnapshotOutcomeBeforeCheckpointFailed
		} else if problem != nil && problem.Code == api.CodeDevSourceDiverged {
			outcome = wire.InitSnapshotOutcomeSourceDiverged
		}
	}
	e.ops.RecordInitSnapshotAttempt(site, outcome, snapDuration)
	// The histogram records every new capture. Keep a budget-aware log for
	// failures and slow attempts so operators can distinguish a tight budget
	// from a stalled vmmd call during triage.
	if snapMS := snapDuration.Milliseconds(); err != nil || snapMS > snapBudget.Milliseconds()/2 {
		e.log.Warn("sched: snapshot capture timing",
			"instance", ins.ID, "ram_mb", ins.RAMMB, "layer_bytes", dep.RootfsBytes,
			"snapshot_ms", snapMS, "budget_ms", snapBudget.Milliseconds(),
			"err", err)
	}
	// A transient capture error keeps the prime's retry (dispatchPrime)
	// until its last attempt; any other platform capture failure, and a
	// transient one on the last attempt, activates without a snapshot,
	// except a managed cache's handoff, which fails so the running cache
	// keeps serving (isManagedCacheHandoff). On the last attempt a transient
	// error activates too: uc1127-umami booted healthy twice on 2026-11-27,
	// both captures hit the 45 s budget, and the release failed as
	// "exceeded the cold-boot RPC budget" with a fix to raise
	// startup_deadline_s (prod hunt r71). Snapshots are a cache (ADR-005).
	if err != nil && outcome == wire.InitSnapshotOutcomeSnapshotFailed && (!retryableSnapshotPrimeError(err) || finalPrimeAttempt(ctx)) &&
		!allowReuse && state.HasSnapshotPrimeAttempt(ctx) {
		if !e.isManagedCacheHandoff(ctx, ins.DeploymentID) {
			return e.activatePrimeWithoutSnapshot(ctx, ins, app, now, err)
		}
		e.log.Warn("sched: managed cache handoff prime capture failed; failing the handoff so the running cache keeps serving",
			"instance", ins.ID, "app", ins.AppID, "deployment", ins.DeploymentID, "err", err)
	}
	if err != nil {
		// Snapshot failed (disk?) — free RAM and land in STOPPED; next wake
		// cold-boots (ADR-005). The app still has a cold-bootable rootfs (§6.2-3).
		// Audit-log it as park_snapshot_error (per the kind taxonomy) so
		// "all park-snapshot failures in the last hour" is queryable.
		e.ledger.Release(ins.ID)
		reason := "snapshot_failed"
		switch outcome {
		case wire.InitSnapshotOutcomeBeforeCheckpointFailed:
			reason = api.CodeBeforeCheckpointFailed
		case wire.InitSnapshotOutcomeSourceDiverged:
			// ADR-740: vmmd already destroyed the patched VM; the next wake
			// restores the unpatched artifact. Expected, not a fault.
			reason = api.CodeDevSourceDiverged
		}
		e.transitionWithKind(ctx, ins.ID, ins.AppID, state.StateStopped, "park_snapshot_error", reason)
		if e.events != nil {
			failedAt := time.Now().UTC()
			e.events.Emit(ctx, events.ParkFailed{
				EmitAt:       failedAt,
				WakeID:       ins.WakeID,
				AppID:        ins.AppID,
				DeploymentID: ins.DeploymentID,
				InstanceID:   ins.ID,
				NodeID:       ins.NodeID,
				StartedAt:    now.UTC(),
				FailedAt:     failedAt,
				Reason:       reason,
			})
		}
		return fmt.Errorf("sched: park: snapshot %s: %w", ins.ID, err)
	}
	var primePayload []byte
	if !allowReuse && state.HasSnapshotPrimeAttempt(ctx) {
		primePayload = e.snapshotWrittenPayload(ctx, ins.ID, ins.StartedAt, ins.DeploymentID, ins.NodeID, vmstate, storageKey, b, state.SnapshotTierInit, nil)
		expected := ins
		expected.State = string(state.StateSnapshotting)
		if err := e.completePrimeHandoff(ctx, expected, state.StateParked, db.NotifySnapshotWritten, primePayload); err != nil {
			return err
		}
	} else {
		e.ledger.Release(ins.ID)
		e.transition(ctx, ins.ID, ins.AppID, state.StateParked)
	}
	// Init-tier capture is the "cold" snapshot the next wake falls back
	// to when no warm row exists or the plan no longer allows warm
	// (issue #470 / PR A / ADR-070). Tagged tier="init" so the
	// snapshot_written payload can be routed by imaged's row writer.
	// The warm tier's row is owned by imaged's snapshot_written
	// subscriber (PR #525) — the engine emits a sibling notify
	// payload (tier=warm) from captureWarmSnapshotLocked on the
	// success path so imaged writes both rows. The engine does NOT
	// write the warm row directly to avoid a unique-violation on
	// (deployment_id, tier) between engine and imaged.
	// Issue #3360: a secret or env change that landed during the capture
	// invalidated snapshots before this one existed. Leave the blob
	// unpublished (GC reclaims it) so the next wake cold-boots.
	if e.runtimeConfigStale(ctx, ins) {
		e.log.Info("sched: park: drop init capture after runtime config change", "instance", ins.ID, "app", ins.AppID)
		if e.events != nil {
			failedAt := time.Now().UTC()
			e.events.Emit(ctx, events.ParkFailed{
				EmitAt: failedAt, WakeID: ins.WakeID, AppID: ins.AppID,
				DeploymentID: ins.DeploymentID, InstanceID: ins.ID, NodeID: ins.NodeID,
				StartedAt: now.UTC(), FailedAt: failedAt, Reason: "runtime_config_changed",
			})
		}
		return nil
	}
	if reused == nil {
		if primePayload != nil {
			if err := e.sendPrimeHandoff(ctx, ins.DeploymentID, db.NotifySnapshotWritten, primePayload); err != nil {
				return err
			}
		} else {
			e.emitSnapshotWritten(ctx, ins.ID, ins.StartedAt, ins.DeploymentID, ins.NodeID, vmstate, storageKey, b, state.SnapshotTierInit, nil)
		}
	}
	// A discarded capture is not a completed park snapshot. Emit the success
	// timeline event only after the local freshness check passed.
	if e.events != nil {
		completedAt := time.Now().UTC()
		e.events.Emit(ctx, events.ParkCompleted{
			EmitAt:       completedAt,
			WakeID:       ins.WakeID,
			AppID:        ins.AppID,
			DeploymentID: ins.DeploymentID,
			InstanceID:   ins.ID,
			NodeID:       ins.NodeID,
			StartedAt:    now.UTC(),
			CompletedAt:  completedAt,
			SnapshotID:   storageKey,
		})
	}
	return nil
}

// captureWarmSnapshotLocked (issue #470 / PR A / ADR-070) is the
// warm-tier counterpart to snapshotAndPark's init-tier capture. It
// runs under appMu inside the Park site — caller already holds the
// lock. The five gates (any one fails → no warm capture) are:
//  1. app.WarmSnapshotEnabled (the operator-opt-in flag — sticky on
//     plan downgrade per ADR-070 §Plan gate)
//  2. acct.Plan.WarmSnapshotAllowed() (the plan-gate that rejects
//     warm at wake time anyway; doing it here too avoids burning
//     pause/resume cycles for nothing)
//  3. ins.FrameworkReadyAt != nil (the PR #543 stamp — a freshly
//     primed instance is not yet warm; this is the only difference
//     between the manual Prime path and the reaper-driven Park path)
//  4. now - FrameworkReadyAt >= app.WarmSnapshotMinMs (the
//     time-since-first-ready floor; A.3 covers the time half of
//     the gate)
//  5. ins.RequestCount >= app.WarmSnapshotMinRequests (ADR-098
//     C10, supersedes ADR-071 PR-C). The per-instance request-
//     count half of the gate. min == 0 is the "disabled" label
//     case (Free/Hobby default) — the gate never opens. The
//     comparison is `count < min` (threshold), not
//     `count % min == 0` (multiple-of-5 regression).
//
// On success: returns (nil, info) after emitting snapshot_written
// {tier:warm}. imaged's snapshot_written subscriber (PR #525) is
// the SINGLE writer of the warm-tier snapshots row — the engine
// does NOT call store.CreateSnapshot for tier=warm directly, to
// avoid a (deployment_id, tier) unique-violation with imaged's
// subscriber. The caller (snapshotAndPark) threads the byte counts
// through for log side-effects only; the audit row's MemBytes come
// from the imaged-side write.
//
// On failure: Destroy + ledger.Release + transitionWithKind(STOPPED,
// warm_capture_error, warm_snapshot_failed). The warm capture runs
// BEFORE the init capture (caller's responsibility), so the VM is
// still live at this point — Destroy releases the jailer / cgroup /
// netns / chroot cleanly. The init capture NEVER runs in this branch
// (the caller returns early). The next wake cold-boots (ADR-005).
func (e *Engine) captureWarmSnapshotLocked(ctx context.Context, ins state.Instance, app state.App) (SnapshotBytes, error) {
	qualifiedFunction := app.Type == "function" && functionlifetime.NativeNode(app.Runtime)
	// Only the qualified Node path recovers checkpointed resources before
	// reopening admission. Profiling still requires terminal capture.
	if app.Manifest.BeforeCheckpoint != nil && !qualifiedFunction || (app.Manifest.Profiling != nil && app.Manifest.Profiling.Enabled) {
		return SnapshotBytes{}, nil
	}
	// Gate 1 + 2: the cheap configuration checks. snapshotAndPark loaded
	// the app immediately before entering SNAPSHOTTING so the resource-shape
	// check and warm-capture gates use the same view of the app.
	if !app.WarmSnapshotEnabled {
		return SnapshotBytes{}, nil
	}
	acct, err := state.AppResourceAccount(ctx, e.store, app)
	if err != nil {
		return SnapshotBytes{}, fmt.Errorf("sched: warm capture: load account: %w", err)
	}
	if !acct.Plan.WarmSnapshotAllowed() {
		return SnapshotBytes{}, nil
	}
	// A managed cache keeps one capture per park, the init capture of its
	// final memory (ADR-20261116192126 amendment 7). A warm capture would be
	// a second, older copy that a canceled park leaves live beside the
	// running VM.
	if e.keepsMemoryAtPark(ctx, app.ID) {
		return SnapshotBytes{}, nil
	}

	// Gates 3-5: framework-ready stamp, time-since-first-ready floor and
	// per-instance request-count floor (ADR-098 C10; `count < min`, not
	// the multiple-of-5 regression of issue #675). A nil FrameworkReadyAt
	// means the runner never sent its DGRAM; WarmSnapshotMinMs is bounded
	// [100, 60000] by apid's edit validator; min_requests == 0 skips the
	// count check (the plan gate keeps Free/Hobby off the warm tier). They
	// live in warmCaptureInstanceGatesOpen,
	// shared with the freeze decision's warmCapturePending so the two
	// cannot drift (Hunt 12 H12-52).
	if !warmCaptureInstanceGatesOpen(app, ins, time.Now()) {
		return SnapshotBytes{}, nil
	}

	// Compute the per-tier storage keys. The /warm/ segment keeps
	// the blobs physically separate from the init tier so imaged's
	// per-tier GC (PR C) can keep 2+2 without conflating them.
	if _, ok := e.reusableSnapshotOn(ctx, ins.DeploymentID, state.SnapshotTierWarm, ins.NodeID); ok {
		return SnapshotBytes{}, nil
	}
	warmMemKey := state.SnapshotCaptureMemKey(ins.DeploymentID, state.SnapshotTierWarm, uuid.NewString())
	warmVMStateStorageKey := state.SnapshotVMStateKey(state.Snapshot{StorageKey: warmMemKey})

	warmCtx, warmCancel := context.WithTimeout(ctx, SnapshotBudgetFor(ins.RAMMB))
	b, err := e.captureSnapshotWithStandards(warmCtx, ins, "", warmMemKey, warmVMStateStorageKey, qualifiedFunction, "warm")
	warmCancel()
	if err != nil {
		if functionExecutionBusyProblem(err) {
			return SnapshotBytes{}, err
		}
		// Warm capture failed. The VM may be in a wedged state
		// (paused — vmmd did the pause but the snapshot RPC
		// failed before resume). Destroy + release + STOPPED so
		// the next wake can cold-boot cleanly. Skip the init
		// capture: there's no warm AND no init to keep — the
		// operator gets a cold-boot next wake (ADR-005).
		destroyErr := e.vmm.Destroy(ctx, ins.NodeID, ins.ID)
		if destroyErr != nil {
			e.log.Warn("sched: warm capture: destroy after snapshot failure", "instance", ins.ID, "err", destroyErr)
			return SnapshotBytes{}, fmt.Errorf("sched: warm capture: source retirement unconfirmed: %w", errors.Join(err, destroyErr))
		}
		e.ledger.Release(ins.ID)
		e.transitionWithKind(ctx, ins.ID, ins.AppID, state.StateStopped, "warm_capture_error", "warm_snapshot_failed")
		if e.ops != nil {
			e.ops.WarmSnapshotErrors("vmm_call").Inc()
		}
		return SnapshotBytes{}, fmt.Errorf("sched: warm capture: vmm WarmSnapshot: %w", err)
	}

	// Success: emit snapshot_written{tier:warm} so imaged's
	// subscriber writes the warm-tier row (PR #525). The init
	// capture (running next in the caller's Park sequence) emits
	// its own snapshot_written{tier:init}; imaged's subscriber
	// fans both out into distinct rows. We do NOT call
	// store.CreateSnapshot tier=warm here to avoid a unique-
	// violation on (deployment_id, tier) with imaged's row.
	vmstatePath := filepath.Join(SnapDir(), strings.TrimPrefix(warmVMStateStorageKey, "snap/"))
	// Issue #3360: see the init-tier counterpart in snapshotAndPark.
	if e.runtimeConfigStale(ctx, ins) {
		e.log.Info("sched: park: drop warm capture after runtime config change", "instance", ins.ID, "app", ins.AppID)
		return SnapshotBytes{}, nil
	}
	readyToParkMs := time.Since(*ins.FrameworkReadyAt).Milliseconds()
	e.emitSnapshotWritten(ctx, ins.ID, ins.StartedAt, ins.DeploymentID, ins.NodeID, vmstatePath, warmMemKey, b, state.SnapshotTierWarm, &warmPromotionEvidence{
		MinRequests:   app.WarmSnapshotMinRequests,
		MinMs:         app.WarmSnapshotMinMs,
		RequestCount:  ins.RequestCount,
		ReadyToParkMs: readyToParkMs,
	})
	return b, nil
}

func (e *Engine) hasEphemeralSecretForInstance(ctx context.Context, ins state.Instance, app state.App) (bool, error) {
	if ins.AppID != app.ID {
		return false, state.ErrConflict
	}
	values, err := e.store.RuntimeAppValuesForDeployment(ctx, app.AccountID, app.ID, ins.DeploymentID)
	if err != nil {
		return false, fmt.Errorf("read owned snapshot policy for deployment %s: %w", ins.DeploymentID, err)
	}
	if values.AccountID != app.AccountID || values.AppID != app.ID || values.DeploymentID != ins.DeploymentID {
		return false, state.ErrConflict
	}
	return runtimeValuesHaveEphemeralSecrets(values), nil
}

// resolveApp loads the app, account, plan limits, and current live deployment a
// wake needs. A missing live deployment is a *api.Problem (an app should always
// have one, invariant §6.2-3).
//
// PR-B (issue #272): the LiveDeployment lookup is scope-aware —
// a non-empty scope reads the scope's live deployment row via
// LiveDeploymentForScope. Empty scope resolves the production graph or
// traffic-bearing production/default deployment. The scope is read from the
// ctx stamped by WithScope at Wake / AdmitInstance /
// AdmitInstanceForDeployment entry points — see engine_scope.go.
func (e *Engine) resolveApp(ctx context.Context, appID string) (state.App, state.Account, api.Limits, state.Deployment, error) {
	app, acct, limits, err := e.resolveAppAccount(ctx, appID)
	if err != nil {
		return state.App{}, state.Account{}, api.Limits{}, state.Deployment{}, err
	}
	dep, err := e.resolveLiveDeployment(ctx, appID)
	if err != nil {
		return state.App{}, state.Account{}, api.Limits{}, state.Deployment{}, err
	}
	app, err = state.ResolveAppForDeployment(ctx, e.store, app, dep)
	if err != nil {
		return state.App{}, state.Account{}, api.Limits{}, state.Deployment{}, fmt.Errorf("sched: resolve workload settings: %w", err)
	}
	return app, acct, limits, dep, nil
}

// resolveLiveDeployment selects the deployment a wake in ctx's scope targets.
func (e *Engine) resolveLiveDeployment(ctx context.Context, appID string) (state.Deployment, error) {
	var dep state.Deployment
	var err error
	scope := ScopeFrom(ctx)
	if scope == "" {
		dep, err = state.ResolveProductionDeployment(ctx, e.store, appID)
	} else {
		dep, err = e.store.LiveDeploymentForScope(ctx, appID, scope)
	}
	if err != nil {
		if errors.Is(err, state.ErrNotFound) && scope == "" {
			return state.Deployment{}, noProductionDeploymentErr(ctx, e.store, appID)
		}
		if errors.Is(err, state.ErrNotFound) {
			return state.Deployment{}, errors.Join(
				ErrPermanentWake,
				api.NewProblem(404, api.CodeNotFound, "No live deployment",
					"the app has no live deployment to wake"),
			)
		}
		return state.Deployment{}, fmt.Errorf("sched: resolve app: live deployment: %w", err)
	}
	return dep, nil
}

func (e *Engine) resolveAppForDeploy(ctx context.Context, appID string) (state.App, state.Account, api.Limits, error) {
	app, acct, limits, err := e.resolveAppAccount(ctx, appID)
	if err != nil {
		return state.App{}, state.Account{}, api.Limits{}, err
	}
	app, err = state.ResolveAppForEnvironment(ctx, e.store, app, ScopeFrom(ctx))
	if err != nil {
		return state.App{}, state.Account{}, api.Limits{}, fmt.Errorf("sched: resolve environment settings: %w", err)
	}
	return app, acct, limits, nil
}

// Runtime paths start with the legacy App projection before applying their
// deployment's immutable pin. Loading a desired head first would also change
// historical deployments without a pin, before the next revision is deployed.
func (e *Engine) resolveAppAccount(ctx context.Context, appID string) (state.App, state.Account, api.Limits, error) {
	app, reused := wakeAppFrom(ctx, appID)
	if !reused {
		var err error
		if app, err = e.store.AppByID(ctx, appID); err != nil {
			return state.App{}, state.Account{}, api.Limits{}, fmt.Errorf("sched: resolve app: %w", err)
		}
		if err := e.checkApplicationStandardAdmission(ctx, app); err != nil {
			return state.App{}, state.Account{}, api.Limits{}, err
		}
	}
	acct, err := state.AppResourceAccount(ctx, e.store, app)
	if err != nil {
		return state.App{}, state.Account{}, api.Limits{}, fmt.Errorf("sched: resolve app: account: %w", err)
	}
	if !acct.Active() {
		return state.App{}, state.Account{}, api.Limits{}, errors.Join(ErrPermanentWake, acct.InactiveProblem())
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		return state.App{}, state.Account{}, api.Limits{}, fmt.Errorf("sched: resolve app: unknown plan %q", acct.Plan)
	}
	return app, acct, limits, nil
}

// loadSealedEnvFor resolves destination environment keys to sealed source names
// in the exact deployment scope. Explicit deployment references select a subset;
// legacy deployments start with all scoped secrets. Environment reference intent
// overlays individual destinations without discarding unmanaged legacy secrets.
// Missing or malformed references abort the boot before staging any values.
// The delivery receipt retains source versions and destination mappings; neither
// receipt nor errors contain ciphertext or secret plaintext.
type sealedEnvDelivery struct {
	Fence      state.RuntimeAppSecretFence
	Entries    []fcvm.SealedEnvEntry
	Candidates []state.AppSecretDeliveryCandidate
	References map[string]string
	AllSecrets bool
}

func (e *Engine) loadSealedEnvFor(ctx context.Context, accountID, appID, scope string, overrideEnvSecrets map[string]string) ([]fcvm.SealedEnvEntry, error) {
	loaded, err := e.loadSealedEnvDeliveryFor(ctx, accountID, appID, scope, overrideEnvSecrets)
	return loaded.Entries, err
}

func (e *Engine) loadSealedEnvDeliveryFor(ctx context.Context, accountID, appID, scope string, overrideEnvSecrets map[string]string) (sealedEnvDelivery, error) {
	return e.resolveSealedEnvDeliveryFor(ctx, accountID, appID, scope, overrideEnvSecrets, true)
}

func (e *Engine) loadSealedEnvDeliveryForTask(ctx context.Context, accountID, appID, scope string, overrideEnvSecrets map[string]string, release bool) (sealedEnvDelivery, error) {
	return e.resolveSealedEnvDeliveryForRole(ctx, accountID, appID, scope, overrideEnvSecrets, true, release)
}

func (e *Engine) resolveSealedEnvDeliveryFor(ctx context.Context, accountID, appID, scope string, overrideEnvSecrets map[string]string, environmentIntent bool) (sealedEnvDelivery, error) {
	return e.resolveSealedEnvDeliveryForRole(ctx, accountID, appID, scope, overrideEnvSecrets, environmentIntent, false)
}

func (e *Engine) resolveSealedEnvDeliveryForRole(ctx context.Context, accountID, appID, scope string, overrideEnvSecrets map[string]string, environmentIntent, release bool) (sealedEnvDelivery, error) {
	return e.resolveSealedEnvDeliveryForRoleWithEmptyAll(ctx, accountID, appID, scope, overrideEnvSecrets, environmentIntent, release, true)
}

// resolveSealedEnvDeliveryForRoleWithEmptyAll distinguishes legacy "deliver
// every scoped secret" requests from an explicit empty reference set. Managed
// scheduled Jobs use the latter: an empty Git definition must never inherit
// secrets merely because the legacy deployment representation was empty.
func (e *Engine) resolveSealedEnvDeliveryForRoleWithEmptyAll(ctx context.Context, accountID, appID, scope string, overrideEnvSecrets map[string]string, environmentIntent, release, emptyMeansAll bool) (sealedEnvDelivery, error) {
	// Defensive collapse: a deployment pre-PR-B may have dep.Scope
	// empty (NULL column). The store surface uses scope='default'
	// everywhere else, so this keeps wake-time behaviour identical
	// to the pre-PR-A path for that deployment.
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	rows, err := e.store.ListAppSecretsInScope(ctx, accountID, appID, scope)
	if err != nil {
		return sealedEnvDelivery{}, fmt.Errorf("load sealed env (account=%s app=%s scope=%s): %w", accountID, appID, scope, err)
	}
	var intent state.AppEnvironmentSecretIntent
	if scoped, ok := e.store.(state.AppEnvironmentSecretIntentReader); ok && environmentIntent {
		var err error
		intent, err = scoped.AppEnvironmentSecretIntent(ctx, accountID, appID, scope)
		if err != nil {
			return sealedEnvDelivery{}, fmt.Errorf("load scoped secret references: %w", err)
		}
	}
	return sealedEnvDeliveryFromRowsWithIntent(rows, accountID, appID, scope, overrideEnvSecrets, release, intent, emptyMeansAll)
}

func sealedEnvDeliveryFromRows(rows []state.AppSecret, accountID, appID, scope string, overrideEnvSecrets map[string]string) (sealedEnvDelivery, error) {
	return sealedEnvDeliveryFromRowsForTask(rows, accountID, appID, scope, overrideEnvSecrets, false)
}

func sealedEnvDeliveryFromRowsForTask(rows []state.AppSecret, accountID, appID, scope string, overrideEnvSecrets map[string]string, release bool) (sealedEnvDelivery, error) {
	return sealedEnvDeliveryFromRowsWithIntent(rows, accountID, appID, scope, overrideEnvSecrets, release, state.AppEnvironmentSecretIntent{}, true)
}

func sealedEnvDeliveryFromRowsWithIntent(rows []state.AppSecret, accountID, appID, scope string, overrideEnvSecrets map[string]string, release bool, intent state.AppEnvironmentSecretIntent, emptyMeansAll bool) (sealedEnvDelivery, error) {
	seen := map[string]bool{}
	for _, row := range rows {
		if row.AccountID != accountID || row.AppID != appID || row.Scope != scope || api.ValidateEnvKey(row.Key) != nil || seen[row.Key] {
			return sealedEnvDelivery{}, fmt.Errorf("invalid runtime secret projection: %w", state.ErrConflict)
		}
		seen[row.Key] = true
	}
	refs := map[string]string{}
	intentSources := map[string]bool{}
	for key, ref := range overrideEnvSecrets {
		if api.ValidateEnvKey(key) != nil || !state.ValidSecretReference(ref) {
			return sealedEnvDelivery{}, fmt.Errorf("invalid secret reference for environment key %q", key)
		}
	}
	all := len(overrideEnvSecrets) == 0 && emptyMeansAll
	if all {
		for _, row := range rows {
			refs[row.Key] = api.SecretRefPrefix + row.Key
		}
	} else {
		for key, ref := range overrideEnvSecrets {
			refs[key] = ref
		}
	}
	refs = intent.EffectiveReferences(refs)
	for key := range intent.References {
		intentSources[key] = true
	}
	index := map[string]state.AppSecret{}
	for _, row := range rows {
		index[row.Key] = row
	}
	requestedSources := map[string]string{}
	var absent []string
	for envKey, ref := range refs {
		if api.ValidateEnvKey(envKey) != nil || !state.ValidSecretReference(ref) {
			return sealedEnvDelivery{}, fmt.Errorf("invalid secret reference for environment key %q", envKey)
		}
		source := strings.TrimPrefix(ref, api.SecretRefPrefix)
		if _, exists := index[source]; !exists {
			absent = append(absent, fmt.Sprintf("%q (-> %q)", envKey, ref))
		}
		if !all || intentSources[envKey] {
			requestedSources[source] = ref
		}
	}
	if len(absent) > 0 {
		sort.Strings(absent)
		return sealedEnvDelivery{}, fmt.Errorf("env_secrets[scope=%s]: missing app_secrets rows for %s; set the secret first via gregale secrets set --scope %s", scope, strings.Join(absent, ", "), scope)
	}
	var eligible []state.AppSecret
	var err error
	if all {
		eligible, err = state.SelectAppSecretsForDelivery(rows, nil, release)
	} else if len(requestedSources) > 0 {
		eligible, err = state.SelectAppSecretsForDelivery(rows, requestedSources, release)
	}
	if err != nil {
		return sealedEnvDelivery{}, err
	}
	allowed := map[string]bool{}
	for _, row := range eligible {
		allowed[row.Key] = true
	}
	// Implicit legacy all-secrets delivery omits migration credentials, while
	// explicit Git aliases cannot bypass the release-task privilege boundary.
	// A build-only secret is skipped, not refused (ADR-20261209114649).
	for source := range requestedSources {
		if !allowed[source] && index[source].SecretClass != state.SecretClassBuild {
			return sealedEnvDelivery{}, fmt.Errorf("secret %q is restricted to release tasks", source)
		}
	}
	var withheld []string
	for envKey, ref := range refs {
		source := strings.TrimPrefix(ref, api.SecretRefPrefix)
		if !allowed[source] {
			if _, explicit := requestedSources[source]; explicit && index[source].SecretClass == state.SecretClassBuild {
				withheld = append(withheld, envKey)
			}
			delete(refs, envKey)
		}
	}
	if len(withheld) > 0 {
		// Names only: a reference to a build-only secret leaves its key unset,
		// and this is the trail from a missing variable back to the class.
		sort.Strings(withheld)
		slog.Default().Info("sched: build-only secrets withheld from workload",
			"app_id", appID, "scope", scope, "env_keys", strings.Join(withheld, ","))
	}
	if release {
		for _, row := range eligible {
			if row.ManagedPostgresBindingID != "" && row.ManagedPostgresAccess == "migration" {
				// Preserve an explicit alias; release-only bindings absent from the
				// serving allowlist still reach the migration task under their own key.
				referenced := false
				for _, ref := range refs {
					if ref == api.SecretRefPrefix+row.Key {
						referenced = true
						break
					}
				}
				if !referenced {
					if _, occupied := refs[row.Key]; occupied {
						return sealedEnvDelivery{}, fmt.Errorf("release secret key %q conflicts with a scoped alias", row.Key)
					}
					refs[row.Key] = api.SecretRefPrefix + row.Key
				}
			}
		}
	}
	keys := make([]string, 0, len(refs))
	for key := range refs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var missing []string
	out := make([]fcvm.SealedEnvEntry, 0, len(refs))
	candidates := make([]state.AppSecretDeliveryCandidate, 0, len(refs))
	selected := map[string]bool{}
	for _, envKey := range keys {
		ref := refs[envKey]
		if api.ValidateEnvKey(envKey) != nil || !state.ValidSecretReference(ref) {
			return sealedEnvDelivery{}, fmt.Errorf("invalid secret reference for environment key %q", envKey)
		}
		row, ok := index[strings.TrimPrefix(ref, api.SecretRefPrefix)]
		if !ok {
			missing = append(missing, fmt.Sprintf("%q (-> %q)", envKey, ref))
			continue
		}
		entry := fcvm.SealedEnvEntry{Key: envKey, Ciphertext: row.Ciphertext, Scope: row.Scope}
		if envKey != row.Key || intentSources[envKey] {
			entry.SourceKey = row.Key
		}
		out = append(out, entry)
		if !selected[row.Key] {
			candidates = append(candidates, state.AppSecretDeliveryCandidate{Scope: row.Scope, Key: row.Key, Version: row.DeliveryVersion})
			selected[row.Key] = true
		}
	}
	if len(missing) > 0 {
		return sealedEnvDelivery{}, fmt.Errorf("env_secrets[scope=%s]: missing app_secrets rows for %s; set the secret first via gregale secrets set --scope %s", scope, strings.Join(missing, ", "), scope)
	}
	return sealedEnvDelivery{Entries: out, Candidates: candidates, References: refs, AllSecrets: all}, nil
}

func (e *Engine) loadDeploymentSealedEnvDelivery(ctx context.Context, accountID, appID string, dep state.Deployment) (sealedEnvDelivery, error) {
	refs, err := envSecretsFromDep(dep)
	if err != nil {
		return sealedEnvDelivery{}, err
	}
	return e.loadSealedEnvDeliveryFor(ctx, accountID, appID, dep.Scope, refs)
}

func (e *Engine) recordAppSecretDelivery(ctx context.Context, boot bootInput, status state.SecretDeliveryStatus, errorCode string) {
	if len(boot.secretDeliveries) == 0 {
		return
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	attemptedAt := time.Now().UTC()
	updated, err := e.store.RecordAppSecretDelivery(recordCtx, state.AppSecretDeliveryResult{
		Fence:     boot.secretFence,
		AccountID: boot.accountID, AppID: boot.appID, WakeID: boot.wakeID, InstanceID: boot.insID,
		Status: status, ErrorCode: errorCode, AttemptedAt: attemptedAt, Candidates: boot.secretDeliveries,
	})
	if err != nil {
		e.log.Warn("sched: record app secret delivery", "app", logsanitize.Field(boot.appID), "wake_id", logsanitize.Field(boot.wakeID), "status", status, "err", err)
		return
	}
	refs := make([]string, 0, len(boot.secretDeliveries))
	for _, candidate := range boot.secretDeliveries {
		refs = append(refs, candidate.Scope+"/"+candidate.Key)
	}
	sort.Strings(refs)
	kind := "secret.delivery_succeeded"
	if status == state.SecretDeliveryFailed {
		kind = "secret.delivery_failed"
	}
	if e.audit != nil {
		e.audit.Emit(recordCtx, kind, &boot.accountID, map[string]any{
			"app_id": boot.appID, "wake_id": boot.wakeID, "instance_id": boot.insID,
			"secret_refs": refs, "staged_count": len(refs), "status_rows_updated": updated,
			"error_code": errorCode, "attempted_at": attemptedAt.Format(time.RFC3339Nano),
		})
	}
}

// envSecretsFromDep preserves legacy empty references and rejects corrupt
// persisted intent. A decode failure must not broaden delivery to all secrets.
func envSecretsFromDep(dep state.Deployment) (map[string]string, error) {
	refs, err := state.DeploymentSecretReferences(dep.OverrideEnvSecrets)
	if err != nil {
		return nil, fmt.Errorf("invalid persisted deployment secret references: %w", err)
	}
	return refs, nil
}

// usableSnapshotForWake (issue #470 / PR A / ADR-055) is the tier-aware
// counterpart to usableSnapshot. It honours the plan gate: a Free or
// Hobby account (WarmSnapshotAllowed() == false) skips the warm-tier
// lookup entirely and reads the init-tier row directly. Pro/Scale
// accounts consult LatestSnapshot, which already ranks warm > init on
// the (tier='warm') DESC, created_at DESC order (PR #525 /
// pkg/state/pgstore.go:5669).
//
// The function is the only place the wake path consults the tier
// column — Phase 3 reads snap.StorageKey and Threads it through
// SnapshotRef{StorageKey: snapKey}, so the "warm row" preference
// surfaces naturally because warm-tier publication keys live at
// <snap/<dep>/warm/mem> vs init's <snap/<dep>/mem>. vmmd resolves
// the key through the StorageBackend, so the storage path is
// transparent to the engine.
//
// Sticky-on-downgrade (ADR-055 §5): apps.warm_snapshot_enabled stays
// true across a Pro→Free downgrade, but the next wake sees the
// init-tier row instead. The warm row is left on disk for the
// customer's eventual re-upgrade; the next park the plan allows
// warm again will pick up where the engine left off.
//
// The third return value is the chosen tier
// ∈ {warm, init, cold_boot_fallback}; the caller (the lone
// usableSnapshotForWake call site in this file) is responsible for
// incrementing the WakeSnapshotTier counter (issue #470 / PR C /
// ADR-074). Returning the tier from this function — instead of
// calling the metric accessor directly — keeps the function
// testable without a metric registry.
func (e *Engine) usableSnapshotForWake(ctx context.Context, deploymentID, plan string, expectedRAMMB int, appProtocol string) (state.Snapshot, bool, string) {
	choice := e.chooseWakeSnapshot(ctx, deploymentID, plan, expectedRAMMB, appProtocol)
	return choice.snap, choice.ok, choice.tier
}

func (e *Engine) snapshotCompatible(ctx context.Context, snap state.Snapshot, expectedRAMMB int, appProtocol string) bool {
	return e.snapshotRejection(ctx, snap, expectedRAMMB, appProtocol) == ""
}

// Cold-boot reasons (spec §6.3, ADR-005). A wake that does not restore
// records exactly one of these on the wake.boot_started event, the
// schedd log and {prefix}_wake_cold_reason_total. The set is closed so the
// metric's label space stays bounded.
const (
	// ColdReasonNoSnapshot: the deployment has never had a snapshot row.
	ColdReasonNoSnapshot = "no_snapshot"
	// ColdReasonSnapshotsStale: snapshot rows exist but none is usable
	// (all stale or pending deletion).
	ColdReasonSnapshotsStale = "snapshots_stale"
	// ColdReasonLookupFailed: the snapshot query itself failed.
	ColdReasonLookupFailed = "snapshot_lookup_failed"
	// ColdReasonFCVersion: captured by a different Firecracker version.
	ColdReasonFCVersion = "fc_version_mismatch"
	// ColdReasonNoDrive: a legacy capture without its writable drive.
	ColdReasonNoDrive = "snapshot_without_drive"
	// ColdReasonRAM: captured at a different guest RAM size.
	ColdReasonRAM = "ram_mismatch"
	// ColdReasonBaseImage: an HTTP/2 or gRPC app's runner base changed.
	ColdReasonBaseImage = "base_image_mismatch"
	// ColdReasonStale: the chosen row was stale (defensive: the latest-row
	// query already excludes stale rows).
	ColdReasonStale = "snapshot_stale"
	// ColdReasonInstanceMode: worker and job instances never restore.
	ColdReasonInstanceMode = "instance_mode"
	// ColdReasonEphemeralSecret: an ephemeral secret prohibits snapshot restore.
	ColdReasonEphemeralSecret = "ephemeral_secret"
	// ColdReasonSecretPolicyUnavailable: policy could not be read, so restore
	// is refused rather than risk loading an image with stale secret state.
	ColdReasonSecretPolicyUnavailable = "secret_policy_unavailable"
)

// ColdReasons is the closed set, in a stable order, for metric
// pre-instantiation and tests.
var ColdReasons = []string{
	ColdReasonNoSnapshot, ColdReasonSnapshotsStale, ColdReasonLookupFailed,
	ColdReasonFCVersion, ColdReasonNoDrive, ColdReasonRAM, ColdReasonBaseImage,
	ColdReasonStale, ColdReasonInstanceMode, ColdReasonEphemeralSecret,
	ColdReasonSecretPolicyUnavailable, ColdReasonCPUIncompatible,
}

// snapshotRejection returns why snap cannot be restored for this wake, or ""
// when it can. The checks run in the order snapshotCompatible always used;
// the RAM check has side effects (it may mark the row stale), so it must
// keep running only after the cheaper checks pass.
func (e *Engine) snapshotRejection(ctx context.Context, snap state.Snapshot, expectedRAMMB int, appProtocol string) string {
	return e.snapshotRejectionFor(ctx, snap, nil, expectedRAMMB, appProtocol, nil)
}

// snapshotRejectionFor is snapshotRejection with the snapshot's deployment
// already in hand (nil reads it). A non-nil receipt receives the
// runtime-config receipt the check read, if it read one.
func (e *Engine) snapshotRejectionFor(ctx context.Context, snap state.Snapshot, dep *state.Deployment, expectedRAMMB int, appProtocol string, receipt *snapshotReceipt) string {
	switch {
	case snap.Stale:
		return ColdReasonStale
	case snap.FCVersion != e.fcVer:
		return ColdReasonFCVersion
	case !e.snapshotRestorableSomewhere(ctx, snap):
		// ADR-20261024225612: no active node's CPU can carry the CPU state
		// this snapshot recorded. The row stays: a compatible node may join.
		return ColdReasonCPUIncompatible
	case state.SnapshotDriveKey(snap) == "":
		// A legacy capture without its writable drive can never be
		// restored, yet as the live row of its tier it holds the
		// (deployment, tier) unique slot, so imaged discards every newer
		// capture in its favour and the deployment cold-boots forever.
		// Retire it like a RAM-incompatible row so the next park's capture
		// becomes the live row.
		e.retireUnrestorableSnapshot(ctx, snap, ColdReasonNoDrive)
		return ColdReasonNoDrive
	case !e.snapshotMatchesRAM(ctx, snap, expectedRAMMB):
		return ColdReasonRAM
	}
	if (appProtocol == api.AppProtocolHTTP2 || appProtocol == api.AppProtocolGRPC) &&
		snap.BaseImageVersion != fcvm.FAAS_BASE_IMAGE_VERSION {
		return ColdReasonBaseImage
	}
	if fresh, err := e.snapshotRuntimeConfigFreshFor(ctx, snap, dep, receipt); err != nil {
		return ColdReasonLookupFailed
	} else if !fresh {
		e.retireUnrestorableSnapshot(ctx, snap, ColdReasonStale)
		return ColdReasonStale
	}
	return ""
}

// retireUnrestorableSnapshot marks a snapshot row that no wake can ever
// restore stale. Best-effort: a failed mark leaves the row as it was and the
// wake still cold-boots.
func (e *Engine) retireUnrestorableSnapshot(ctx context.Context, snap state.Snapshot, reason string) {
	if snap.ID == "" {
		return
	}
	if err := e.store.MarkSnapshotStale(ctx, snap.ID); err != nil {
		e.log.Warn("wake: mark unrestorable snapshot stale", "snapshot_id", snap.ID,
			"deployment_id", snap.DeploymentID, "reason", reason, "err", err)
		return
	}
	e.log.Info("wake: retired unrestorable snapshot", "snapshot_id", snap.ID,
		"deployment_id", snap.DeploymentID, "tier", snap.Tier, "reason", reason)
}

// wakeSnapshotChoice is chooseWakeSnapshot's decision. On a cold boot,
// coldReason says why and rejected holds the init-tier row that was refused
// (zero when there was none).
type wakeSnapshotChoice struct {
	snap       state.Snapshot
	ok         bool
	tier       string
	coldReason string
	rejected   state.Snapshot
	// receipt is the chosen snapshot's runtime-config receipt when the
	// choice read it. A receipt is written with its snapshot and never
	// changes, so the boot reuses it instead of reading it again.
	receipt snapshotReceipt
	// locality is the chosen snapshot's locality, read while the choice
	// checked it.
	locality snapshotLocalityRead
	// fallbacks are live rows of other CPU platforms the wake may restore
	// when every node that can restore snap is full (ADR-20261024225612
	// amendment 1). They are not checked yet.
	fallbacks []state.Snapshot
}

// snapshotReceipt is one read of a snapshot's runtime-config receipt.
type snapshotReceipt struct {
	snapshotID string
	inputs     state.RuntimeConfigInputs
	exists     bool
}

// chooseWakeSnapshot is usableSnapshotForWake plus the reason a cold boot was
// chosen. The init tier decides the reason: it is the last tier every plan
// falls back to.
func (e *Engine) chooseWakeSnapshot(ctx context.Context, deploymentID, plan string, expectedRAMMB int, appProtocol string) wakeSnapshotChoice {
	// One live row per CPU platform per tier (ADR-20261024225612
	// amendment 1): take the newest that passes.
	if planAllowsWarm(plan) {
		if warms, _, err := e.liveTier(ctx, deploymentID, state.SnapshotTierWarm); err == nil {
			for _, warm := range warms {
				if e.snapshotCompatible(ctx, warm, expectedRAMMB, appProtocol) {
					return wakeSnapshotChoice{snap: warm, ok: true, tier: wakeTierWarm}
				}
			}
		}
	}
	inits, _, err := e.liveTier(ctx, deploymentID, state.SnapshotTierInit)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return wakeSnapshotChoice{tier: wakeTierColdBootFallback, coldReason: ColdReasonNoSnapshot}
	case err != nil:
		return wakeSnapshotChoice{tier: wakeTierColdBootFallback, coldReason: ColdReasonLookupFailed}
	}
	rejected, firstReason := state.Snapshot{}, ""
	for i, snap := range inits {
		reason := e.snapshotRejection(ctx, snap, expectedRAMMB, appProtocol)
		if reason == "" {
			return wakeSnapshotChoice{snap: snap, ok: true, tier: wakeTierInit}
		}
		if i == 0 {
			rejected, firstReason = snap, reason
		}
	}
	return wakeSnapshotChoice{tier: wakeTierColdBootFallback, coldReason: firstReason, rejected: rejected}
}

// guestRAMMB is the memory vmmd boots a deployment's guest with: the app's RAM
// plus explicitly allocated companion RAM (fcvm.wakeGuestMemoryMiB). Snapshot
// RAM checks compare against it; production-us rc.251 rejected every companion
// deployment's snapshot against the app RAM alone. An unknown companion shape
// returns 0, which skips the check and leaves vmmd's restore gate in charge.
func (e *Engine) guestRAMMB(ctx context.Context, deploymentID string, appRAMMB int) int {
	if appRAMMB <= 0 {
		return appRAMMB
	}
	sidecarMBs, err := e.store.DeploymentSidecarRAMs(ctx, deploymentID)
	if err != nil {
		e.log.Warn("wake: companion RAM unknown; deferring snapshot RAM check to vmmd",
			"deployment_id", deploymentID, "err", err)
		return 0
	}
	return api.BillableRAMMBWithSidecars(appRAMMB, sidecarMBs) - api.PerVMOverheadMB
}

// snapshotMatchesRAM rejects machine-state artifacts created for a different
// Firecracker memory size. Zero-byte metadata is accepted for legacy rows
// whose writers did not record mem_bytes; vmmd remains the compatibility gate
// for those snapshots. A known mismatch is retired immediately so subsequent
// wakes skip it without repeating the failed selection.
func (e *Engine) snapshotMatchesRAM(ctx context.Context, snap state.Snapshot, expectedRAMMB int) bool {
	if snap.MemBytes <= 0 || expectedRAMMB <= 0 {
		return true
	}
	expectedBytes := int64(expectedRAMMB) << 20
	if snap.MemBytes == expectedBytes {
		return true
	}
	if err := e.store.MarkSnapshotStale(ctx, snap.ID); err != nil {
		e.log.Warn("wake: mark RAM-incompatible snapshot stale",
			"snapshot_id", snap.ID,
			"deployment_id", snap.DeploymentID,
			"err", err)
	}
	e.log.Warn("wake: reject RAM-incompatible snapshot",
		"snapshot_id", snap.ID,
		"deployment_id", snap.DeploymentID,
		"snapshot_mem_bytes", snap.MemBytes,
		"expected_mem_bytes", expectedBytes)
	return false
}

// planAllowsWarm is a thin wrapper that resolves the plan's
// WarmSnapshotAllowed() at the Wake site without dragging the
// whole api.Limits table into engine.go's import graph. Returns
// false for unknown plans (Free/Hobby/explicit false) and true only
// for Pro/Scale. The string form is what the Wake already has on
// hand (acct.Plan) so we don't re-resolve the api.Limits row.
func planAllowsWarm(plan string) bool {
	p := api.Plan(plan)
	return p.WarmSnapshotAllowed()
}

// StuckReason is the watchdog's reason for forcing a transition
// (spec §6.1 budgets: WAKING ≤5s, COLD_BOOTING ≤30s, SNAPSHOTTING ≤20s).
// Each constant maps to one {from, to} terminal state pair in
// KillStuck. The values are stable (wire format for the audit log + the
// ops metric labels).
type StuckReason string

const (
	StuckWakingTimeout   StuckReason = "waking_timeout"
	StuckColdBootTimeout StuckReason = "cold_boot_timeout"
	StuckSnapshotTimeout StuckReason = "snapshot_timeout"
)

// Wake-tier label values (issue #470 / PR C / ADR-074). These
// match the pre-instantiated Prometheus counter labels
// {warm, init, cold_boot_fallback} on
// {prefix}_wake_snapshot_tier_total. Kept as a typed string const
// set rather than state.SnapshotTier* because the counter label
// for the cold-boot case is a metric-only concern, not a snapshot
// row tier.
const (
	wakeTierWarm             = "warm"
	wakeTierInit             = "init"
	wakeTierColdBootFallback = "cold_boot_fallback"
)

// expectedStateForReason returns the source state the row must be in
// for the supplied timeout reason. Used by KillStuck's pre-check.
func expectedStateForReason(r StuckReason) state.State {
	switch r {
	case StuckWakingTimeout:
		return state.StateWaking
	case StuckColdBootTimeout:
		return state.StateColdBooting
	case StuckSnapshotTimeout:
		return state.StateSnapshotting
	default:
		return ""
	}
}

// terminalStateForReason picks the spec §6.1 transition target:
//   - WAKING → COLD_BOOTING (the "fall back" branch; we abandon this
//     row and let the next wake start a fresh cold-boot).
//   - COLD_BOOTING → FAILED.
//   - SNAPSHOTTING → STOPPED.
func terminalStateForReason(r StuckReason) state.State {
	switch r {
	case StuckWakingTimeout:
		return state.StateColdBooting
	case StuckColdBootTimeout:
		return state.StateFailed
	case StuckSnapshotTimeout:
		return state.StateStopped
	default:
		return ""
	}
}

// KillStuck is the spec §6.1 watchdog's terminal action on a stuck
// row. It runs under appMu, re-reads the row, and only acts if the
// state matches the reason's source state (a Wake / Park that
// completed during the watchdog's planning time must not be
// double-killed). The fast path returns nil for the no-op case so a
// goroutine that just raced us is safe.
//
// KillStuck destroys the vmmd-side VM with a 5s deadline before releasing
// admission or publishing the outcome. Failed teardown keeps the resident
// state and reservation for retry and scheduler restart recovery (ADR-470).
func (e *Engine) KillStuck(ctx context.Context, instanceID, appID string, reason StuckReason) error {
	if reason != StuckWakingTimeout && reason != StuckColdBootTimeout && reason != StuckSnapshotTimeout {
		return fmt.Errorf("sched: KillStuck: unknown reason %q", reason)
	}

	release := e.lockApp(appID)
	defer release()

	fresh, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		// A missing row or failed read is not proof that vmmd stopped the guest.
		return fmt.Errorf("sched: KillStuck: read instance %s: %w", instanceID, err)
	}

	want := expectedStateForReason(reason)
	if state.State(fresh.State) != want {
		// Another lifecycle operation owns the new state and its reservation.
		// A completed wake may still be running; leave its capacity intact.
		return nil
	}
	// Qualification reservations have an attempt-bound native owner. Their
	// capture/restore may legitimately outlive the ordinary cold-boot sweep,
	// and only the attempt's retirement (or its recovery after lease expiry)
	// can release physical resources and capacity. A generic Destroy here
	// cancels the restore before its backing images have finished staging.
	if executions, ok := e.store.(state.EnvironmentQualificationExecutionStore); ok {
		status, err := executions.EnvironmentQualificationExecution(ctx, instanceID)
		switch {
		case err == nil:
			if status.Execution.InstanceID != instanceID {
				return state.ErrConflict
			}
			return nil
		case errors.Is(err, state.ErrNotFound):
			// An ordinary instance still belongs to the regular watchdog.
		case err != nil:
			return fmt.Errorf("sched: KillStuck: inspect qualification execution %s: %w", instanceID, err)
		}
	}

	terminal := terminalStateForReason(reason)

	// appMu is process-local, so the schedd that owns this wake may run on
	// another node and publish RUNNING while this one tears the VM down.
	// Claim a WAKING row before Destroy (ADR-640): the owner's publication
	// expects WAKING and aborts on the lost CAS instead of exposing a RUNNING
	// row with no VM. COLD_BOOTING still counts RAM, so a failed Destroy
	// keeps the reservation and the cold-boot sweep retries it (ADR-470).
	claimed := false
	if reason == StuckWakingTimeout {
		if err := e.store.UpdateInstanceStateIf(ctx, instanceID, string(want), string(terminal)); err != nil {
			if errors.Is(err, state.ErrConflict) {
				return nil
			}
			return fmt.Errorf("sched: KillStuck: claim instance %s: %w", instanceID, err)
		}
		claimed = true
		e.recordCommittedInstanceTransition(ctx, fresh, want, terminal, appID, "watchdog_timeout", string(reason))
	}

	// Retain both the resident state and reservation until vmmd confirms
	// teardown. A failed attempt remains visible to the next watchdog sweep
	// and to SeedLedger after a scheduler restart (ADR-470).
	if err := e.timedDestroy(ctx, fresh.NodeID, instanceID, 5*time.Second); err != nil {
		return fmt.Errorf("sched: KillStuck: destroy instance %s: %w", instanceID, err)
	}
	e.ledger.Release(instanceID)

	// Final state write + audit-log emission. transitionWithKind
	// (commit 4) handles the events row's AppendEvent call as part
	// of the normal transition path; we just supply the kind and
	// reason so the audit row is searchable on `kind='watchdog_timeout'`.
	// issue #517 / PR-C / ADR-064 — emit wake.stalled alongside the
	// legacy watchdog_timeout audit row. The legacy row is preserved
	// for GDPR-export compatibility (backwards-compat invariant per
	// the plan); the typed row gives the customer-facing timeline
	// endpoint a structured payload with the exact reason.
	if e.events != nil {
		e.events.Emit(ctx, events.Stalled{
			EmitAt:     time.Now().UTC(),
			WakeID:     fresh.WakeID,
			AppID:      appID,
			InstanceID: instanceID,
			NodeID:     fresh.NodeID,
			Reason:     string(reason),
		})
	}
	if !claimed {
		e.transitionWithKind(ctx, instanceID, appID, terminal, "watchdog_timeout", string(reason))
	}
	if e.ops != nil {
		e.ops.WatchdogKills(string(reason), string(terminal)).Inc()
	}

	// Error-explanations cluster (spec §6.4 amendment 1): a timeout while
	// preparing the deployment's first snapshot marks that deployment failed
	// with actionable startup prose. A customer wake can also cold boot after
	// a snapshot miss; that failure belongs to the instance and must not remove
	// an already-live deployment from routing.
	// Best-effort: SetDeploymentFailedEx failure doesn't block the
	// instance transition (the transition is the source of truth
	// for the customer-facing timeline).
	if reason == StuckColdBootTimeout && fresh.DeploymentID != "" {
		dep, err := e.store.DeploymentByID(ctx, fresh.DeploymentID)
		if err != nil {
			e.log.Warn("watchdog: load deployment for cold-boot timeout", "deployment", fresh.DeploymentID, "err", err)
		} else if dep.Status == state.DeploySnapshotting {
			p := api.NewProblem(422, api.CodeAppStartupTimeout,
				"app did not become ready in time",
				fmt.Sprintf("watchdog forced the instance to failed after the cold-boot budget elapsed (instance=%s, app=%s)", instanceID, appID))
			_ = whycopy.Decorate(p, api.CodeAppStartupTimeout, nil)
			if _, err := e.store.SetDeploymentFailedEx(ctx, fresh.DeploymentID,
				api.CodeAppStartupTimeout,
				fmt.Sprintf("%sinstance=%s", watchdogColdBootFailurePrefix, instanceID),
				p.Hint, p.Why, p.Fix, nil,
			); err != nil {
				e.log.Warn("watchdog: stamp app_startup_timeout failed", "deployment", fresh.DeploymentID, "err", err)
			}
		}
	}
	return nil
}

// DestroyForLivenessFailure is the liveness-probe-triggered destroy
// path (issue #554 / ADR-078). The vmmd poll goroutine calls
// Manager.ReportLivenessFailed (pkg/fcvm/manager.go) when the
// consecutive-failure counter reaches the per-plan N (default 3);
// the vmmd relay drains into this method. The method is the
// mirror of KillStuck — same destroy + transition + audit shape —
// with two liveness-specific invariants:
//
//  1. MarkSnapshotStale is called eagerly on the instance's
//     snap_id BEFORE the destroy commits, so the next Wake
//     cold-boots from rootfs per ADR-005 ("snapshot of a wedged
//     VM is a wedged VM"). Without this, the cold-boot path
//     would silently restore the wedged snapshot and the
//     customer-facing outage persists.
//
//  2. TouchInstancesLastSeen is called on the destroyed instance
//     so the new cold-boot instance's idle budget restarts on a
//     fresh slate (issue #554 §implementation notes, user-confirmed
//     choice: "Yes — reset on restart"). The destroyed instance's
//     reaper grace is irrelevant because the VM is gone; the
//     new instance's first-request timestamp is the source of
//     truth for the §13 idle reaper.
//
// `reason` is the wire-side string from the vmmd poll goroutine
// (probe set {liveness_n_consecutive, liveness_timeout,
// liveness_conn_refused, liveness_conn_err, liveness_non_200} plus
// source classifications {liveness_infrastructure,
// liveness_process_exited, liveness_memory_starved}). Infrastructure is
// recoverable but is deliberately excluded from the app-wide
// permanent-eviction budget; process_exited and memory_starved remain
// eligible for that budget.
// Audit-kind discriminator is `liveness_failed` (the state-machine
// event); `reason` lands in the audit row's data JSON so the
// dashboard can group by outcome class.
func (e *Engine) DestroyForLivenessFailure(ctx context.Context, instanceID, reason string) error { //nolint:contextcheck // terminal cleanup must outlive vmmd's canceled liveness RPC.
	// This RPC is the authoritative terminal cleanup after vmmd observed a
	// dead guest. vmmd cancels its liveness loop while the destroy RPC is in
	// flight, so retaining the incoming context can cancel the DB transition
	// and leave the instance row RUNNING even though Firecracker is gone.
	// Keep trace values, detach cancellation, and apply a bounded cleanup
	// deadline long enough for the VMM destroy ceiling plus state writes.
	if ctx == nil {
		ctx = context.Background()
	}
	cleanupCtx, cleanupCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cleanupCancel()
	ctx = cleanupCtx

	// Two reads: a fresh InstanceByID for the app_id +
	// deployment_id, then a re-read under the lock to confirm
	// state hasn't moved. Read errors do not establish teardown and must
	// preserve the admission reservation.
	fresh, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("sched: liveness: read instance %s: %w", instanceID, err)
	}
	appID := fresh.AppID
	deploymentID := fresh.DeploymentID

	// Acquire the app lock so a parallel Wake / Park for the
	// same app observes a consistent state. The lock is the
	// same one KillStuck takes.
	release := e.lockApp(appID)
	defer release()

	// Re-read under the lock for the state-machine check.
	freshLocked, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("sched: liveness: read instance %s: %w", instanceID, err)
	}
	if err := ValidateFailureReportSource(ctx, freshLocked); err != nil {
		return err
	}
	if state.State(freshLocked.State) != state.StateRunning {
		// The operation that moved the row owns its reservation. It may
		// still hold a resident guest, for example while snapshotting.
		return nil
	}

	// Eagerly mark the deployment's latest snapshot stale so the
	// next Wake cold-boots. This is the load-bearing invariant
	// per ADR-005 — a wedged snapshot is never restored. We
	// resolve the snap via LatestSnapshotForTier because the
	// Instance row doesn't carry the snap_id directly;
	// useableSnapshotForWake will return false on the next Wake
	// after the stale flag flips, forcing a cold boot. Both
	// warm and init tiers are flipped so the next Wake on either
	// plan tier (Free/Hobby cold-boot only; Pro/Scale picks
	// warm first) sees the stale flag.
	for _, tier := range []string{state.SnapshotTierWarm, state.SnapshotTierInit} {
		// Every CPU platform's row (ADR-20261024225612 amendment 1).
		rows, terr := state.LiveSnapshotsForTier(ctx, e.store, deploymentID, tier)
		if terr != nil {
			if reason == fcvm.LivenessReasonImageHealthcheck {
				return fmt.Errorf("sched: image healthcheck: read %s snapshot: %w", tier, terr)
			}
			continue
		}
		for _, snap := range rows {
			if err := e.store.MarkSnapshotStale(ctx, snap.ID); err != nil {
				if reason == fcvm.LivenessReasonImageHealthcheck {
					return fmt.Errorf("sched: image healthcheck: invalidate snapshot %s: %w", snap.ID, err)
				}
				e.log.Warn("liveness: mark snapshot stale", "instance", instanceID, "snap_id", snap.ID, "tier", tier, "err", err)
			}
		}
	}

	// Reset the idle timer on the destroyed instance so the
	// replacement cold-boot instance's idle budget starts fresh
	// (issue #554 §implementation notes, user-confirmed: "Yes —
	// reset on restart"). TouchInstancesLastSeen takes a batch;
	// a 1-element batch is the API shape the existing
	// pgstore-side wrapper supports.
	now := time.Now().UTC()
	if _, terr := e.store.TouchInstancesLastSeen(ctx, []state.InstanceTouch{
		{InstanceID: instanceID, LastRequest: now},
	}); terr != nil {
		e.log.Warn("liveness: touch instances last seen", "instance", instanceID, "err", terr)
	}

	// A failed destroy leaves RUNNING and its admission reservation intact.
	// Do not publish a completed restart or admit its replacement until
	// vmmd confirms teardown (ADR-470).
	if err := e.timedDestroy(ctx, freshLocked.NodeID, instanceID, 5*time.Second); err != nil {
		return fmt.Errorf("sched: liveness: destroy instance %s: %w", instanceID, err)
	}
	e.ledger.Release(instanceID)

	// Audit row + metric. The audit kind is
	// `instances.liveness_failed` so the customer's
	// `GET /v1/audit-events?kind_prefix=instances.liveness_*`
	// filter surfaces it; the data JSON carries the
	// reason + fail-count snapshot for the operator.
	if e.events != nil {
		e.events.Emit(ctx, events.LivenessFailed{
			EmitAt:       now,
			InstanceID:   instanceID,
			AppID:        appID,
			DeploymentID: deploymentID,
			Reason:       reason,
		})
	}

	// RUNNING → STOPPED with the liveness_failed kind. The
	// reason field lands in the audit row's data JSON.
	// transitionWithKind (engine.go:3597-3648) is the existing
	// helper — pass `"liveness_failed"` as the kind and the
	// reason as the cause.
	e.transitionWithKind(ctx, instanceID, appID, state.StateStopped, "liveness_failed", reason)
	if freshLocked.Mode == string(state.InstanceModeWorker) {
		e.scheduleWorkerReconcile(ctx, deploymentID)
	}

	// Counter emission. The (app, deployment) label set is
	// bounded by the plan's deployed_apps × deployments size
	// (Hobby: 5 apps, Pro: 25 apps, Scale: 100 apps). Empty
	// tuples are collapsed to "unknown" inside the metrics
	// accessor.
	if e.ops != nil {
		e.ops.LivenessRestarts(appID, deploymentID).Inc()
	}

	// Error-explanations cluster (spec §6.4 amendment 1): stamp
	// the deployment as failed with the matching cluster code so
	// `gregale inspect <slug> --errors` can lift the whycopy prose
	// post-mortem. The reason→code mapping is closed-set:
	// liveness_unauthorized → app_healthz_unauthorized (the only
	// cluster code the liveness path emits); the other liveness
	// outcomes stay un-coded (legacy path). Best-effort — a
	// SetDeploymentFailedEx failure is logged but doesn't block
	// the destroy+transition path.
	if deploymentID != "" && reason == "liveness_unauthorized" {
		problem := &api.Problem{
			Code:   api.CodeAppHealthzUnauthorized,
			Status: 422,
			Title:  api.CodeAppHealthzUnauthorized,
		}
		_ = whycopy.Decorate(problem, api.CodeAppHealthzUnauthorized, nil)
		if _, terr := e.store.SetDeploymentFailedEx(ctx,
			deploymentID,
			api.CodeAppHealthzUnauthorized,
			"healthz returned 401 after 3 consecutive probes",
			problem.Hint, problem.Why, problem.Fix, nil); terr != nil {
			e.log.Warn("liveness: stamp deployment failed",
				"instance", instanceID, "deployment_id", deploymentID, "err", terr)
		}
	}

	// Sliding-window check: N confirmed guest restarts in the window parks the
	// parent app so further traffic is rejected at the wake gate.
	// shouldPark=true flips apps.status='evicted_cold' + emits
	// the instances.parked_liveness_exhausted audit row. Best-effort:
	// the destroy above is the source of truth; a window miss
	// just means the next liveness failure repaints the same
	// state. Infrastructure-correlated recovery is intentionally
	// excluded: it can replace a VM, but it cannot permanently
	// evict a healthy app. A destroy timeout is excluded too,
	// because the control plane has no proof that a restart completed.
	// nil window → no check (test-only opt-out).
	budgetedRestart := fcvm.LivenessReasonBudgeted(reason)
	if !budgetedRestart {
		e.log.Info("liveness: restart excluded from eviction budget",
			"instance", instanceID,
			"reason", reason,
			"destroy_succeeded", true)
	}
	if e.livenessWindow != nil && budgetedRestart {
		if shouldPark, _ := e.livenessWindow.RecordRestartOnNode(deploymentID, freshLocked.NodeID, now); shouldPark {
			if err := e.ParkDeployment(ctx, deploymentID, "liveness_exhausted"); err != nil {
				e.log.Warn("liveness: park deployment failed", "deployment", deploymentID, "err", err)
			}
		}
	}
	// Issue #586 / ADR-129 / cluster C commit 12: persist the
	// lifetime restart counter on the deployments row so a
	// schedd restart doesn't reset the signal. Best-effort: the
	// in-memory LivenessWindow is the runtime decision authority;
	// a column bump miss just means the persistent source-of-truth
	// lags by one restart (the next bump catches up). Mirrors the
	// AuditWriteFail warning posture above — log + continue.
	if budgetedRestart {
		if err := e.store.RecordRestart(ctx, deploymentID); err != nil {
			e.log.Warn("liveness: persist restart count failed", "deployment", deploymentID, "err", err)
		}
	}
	return nil
}

// ForceColdBootNextWake is the legacy unary recovery primitive. It atomically
// advances the deployment recovery generation and invalidates both snapshot
// tiers. Each call is a new action; the HTTP operator-intent path provides
// durable claim fencing, result replay and an atomic audit handoff (ADR-1523).
func (e *Engine) ForceColdBootNextWake(ctx context.Context, deploymentID string) ([]string, error) {
	store, ok := e.store.(state.SnapshotRecoveryStore)
	if !ok {
		return nil, fmt.Errorf("store lacks atomic snapshot recovery support")
	}
	result, err := store.InvalidateSnapshotRecovery(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	return result.SnapshotIDs, nil
}

// ForceRestart (P2d of the operator-side observability follow-up mega-PR)
// is the operator-initiated kill-instance + cold-boot-on-next-wake
// primitive. Routes through operator_intents (kind = 'force_restart',
// schema CHECK widened by migrations/00446); the schedd subscriber
// (operator_intent_subscriber.go) dispatches here.
//
// Distinction from siblings:
//   - Engine.Park (force-park primitive) → idempotent stop, no
//     snapshot flip.
//   - Engine.ForceColdBootNextWake (force-cold-boot primitive) →
//     snapshot-policy flip only, no instance destroy.
//   - Engine.DestroyForLivenessFailure (vmmd retry-loop drain) →
//     destroy-side, swallows errors.
//   - Engine.ForceRestart (here) → destroy-side AND snapshot flip,
//     surfaces errors. The third primitive in the
//     `operator_intents.kind` closed set.
//
// Locking: acquires e.lockApp(app_id) — same lock the watchdog +
// Park paths take. A customer-driven Park racing this call observes
// a consistent state under the lock; the locked re-read flips the
// state-gate result.
//
// State-machine: RUNNING → STOPPED via transitionWithKind (the
// §6.2 invariant; CanTransition inside transitionWithKind validates
// the edge). The kind discriminator is "force_restart" — distinct
// from DestroyForLivenessFailure's "liveness_failed" so audit-log
// readers can separate operator actions from watchdog kills.
//
// Returns the snap IDs marked stale so the schedd subscriber can
// populate operator_intents.snap_ids_marked_stale (visible via
// GET /v1/admin/operator-intents/{id}). Returns state.ErrInstanceNotRunning
// when the locked re-read observes a non-RUNNING state — the
// race-loser posture documented on the sentinel.
func (e *Engine) ForceRestart(ctx context.Context, instanceID, reason string) ([]string, error) {
	// Initial read for app_id + deployment_id.
	fresh, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("sched: force_restart: initial read instance %s: %w", instanceID, err)
	}
	appID := fresh.AppID
	deploymentID := fresh.DeploymentID

	// Acquire the app lock so a parallel Wake / Park / prior
	// watchdog for the same app observes a consistent state.
	release := e.lockApp(appID)
	defer release()

	// Re-read under the lock for state-machine validation. If
	// the row vanished between the two reads (Park by the
	// customer, retention sweep), surface the read error so the
	// operator sees the truth — same posture as
	// DestroyForWorkloadOOMFailure's review-finding-#4 fix at
	// engine.go:5280-5293.
	freshLocked, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return nil, fmt.Errorf("sched: force_restart: locked read instance %s: %w", instanceID, err)
	}
	if state.State(freshLocked.State) != state.StateRunning {
		// Race: a customer-driven Park / Destroy (or a prior
		// force-restart) won the lock. The desired end-state
		// (instance no longer running) is achieved. The
		// caller (schedd subscriber) stamps the operator_intent
		// row failed with state.ErrInstanceNotRunning so the
		// audit trail records the admin click was an
		// idempotent no-op. The operation that moved the row retains
		// ownership of any resident capacity.
		return nil, state.ErrInstanceNotRunning
	}

	// Eagerly mark the deployment's latest snapshot stale so
	// the next Wake cold-boots. ADR-005 invariant — an
	// operator-initiated kill is also implicitly a
	// kill-the-snapshot so a wedged snap is never restored.
	// Both warm + init tiers (parallel to ForceColdBootNextWake
	// at engine.go:5217).
	var snapIDs []string
	for _, tier := range []string{state.SnapshotTierWarm, state.SnapshotTierInit} {
		// Every CPU platform's row (ADR-20261024225612 amendment 1).
		rows, terr := state.LiveSnapshotsForTier(ctx, e.store, deploymentID, tier)
		if terr != nil {
			continue
		}
		for _, snap := range rows {
			if merr := e.store.MarkSnapshotStale(ctx, snap.ID); merr != nil {
				e.log.Warn("force_restart: mark snapshot stale",
					"instance", instanceID,
					"snap_id", snap.ID,
					"tier", tier,
					"err", merr.Error())
				continue
			}
			snapIDs = append(snapIDs, snap.ID)
		}
	}

	// Reset the idle timer on the destroyed instance so the
	// replacement cold-boot instance's idle budget starts fresh
	// (issue #554 §implementation notes — same precedent as
	// DestroyForLivenessFailure + DestroyForWorkloadOOMFailure).
	now := time.Now().UTC()
	if _, terr := e.store.TouchInstancesLastSeen(ctx, []state.InstanceTouch{
		{InstanceID: instanceID, LastRequest: now},
	}); terr != nil {
		e.log.Warn("force_restart: touch instances last seen", "instance", instanceID, "err", terr)
	}

	// Surface the destroy error — operator-initiated, not
	// retry-loop (same rationale as the read-error surfaces
	// above). The snap-stale work above is durable; the destroy
	// is the operator-visible status. If the destroy fails the
	// operator sees (snapIDs, err) on the wire and via the
	// terminal operator_intent row.
	if err := e.timedDestroy(ctx, freshLocked.NodeID, instanceID, 5*time.Second); err != nil {
		return snapIDs, fmt.Errorf("sched: force_restart: destroy instance %s: %w", instanceID, err)
	}

	// RUNNING → STOPPED with kind "force_restart". The operator's
	// reason lands in the events row's data JSON. transitionWithKind
	// does the CanTransition guard internally (engine.go:5569+).
	// Counter emission: deliberately omitted. LivenessRestarts +
	// WorkloadOOMKills are the workload-initiated labels.
	// Operator actions are tracked separately by the operator_intent
	// rows + the terminal operator.action.<verb>.outcome audit
	// rows; adding a third ops counter would create a fourth
	// source of truth for the same volume.
	changed, transitionErr := e.transitionWithKindCAS(ctx, instanceID, appID, state.StateStopped, "force_restart", reason)
	if transitionErr != nil {
		return snapIDs, fmt.Errorf("sched: force_restart: save stopped state: %w", transitionErr)
	}
	if !changed {
		return snapIDs, fmt.Errorf("sched: force_restart: stopped state transition was refused")
	}
	e.ledger.Release(instanceID)

	return snapIDs, nil
}

// DestroyForWorkloadOOMFailure (Cluster C / ADR-121) is the
// workload-OOM-triggered destroy path. The producer chain is:
//
//	guest/init/cgroup_partition_linux.go::WatchOOM
//	  (cgroup.events oom_kill delta on the per-VM cgroup v2 leaf)
//	  → guest/init/framework_ready_emit.go::EmitWorkloadOOM
//	    (vsock DGRAM type 0x05 on port 1027)
//	  → cmd/vmmd/framework_ready_recv.go::dispatchWorkloadOOM
//	  → pkg/fcvm/manager.go::ReportWorkloadOOM
//	  → cmd/vmmd main → scheddgrpc::Server.ReportWorkloadOOM
//	  → here
//
// Distinct from DestroyForLivenessFailure:
//   - The workload is dead by the time the signal arrives (the
//     kernel killed it; the guest-init process is still alive
//     enough to emit the DGRAM, but the customer's process is not).
//   - The observed payload (peakMB, planMB) is carried through;
//     the whycopy Observed closure templates it into the
//     deployment row's stored Hint/Why/Fix.
//   - The audit kind is "workload_oom_failed" (the new
//     events.WorkloadOOMFailed), not "liveness_failed".
//   - No liveness-window sliding check (the workload OOM is a
//     distinctive failure mode — a customer hitting the RAM cap
//     doesn't necessarily mean the app is misconfigured; they may
//     just need to upgrade plan).
//
// The state-machine lock + re-read shape, snapshot-stale + touch
// + transition + counter increment are mirrored from
// DestroyForLivenessFailure because the failure-detection surface
// is the same (a vmmd-initiated destroy event), only the trigger
// and the stamping differ.
//
// Read and destroy failures propagate and retain admission ownership.
// Deployment stamps remain best-effort after confirmed teardown.
func (e *Engine) DestroyForWorkloadOOMFailure(ctx context.Context, instanceID string, peakMB, planMB int) error {
	// Two reads: a fresh InstanceByID for the app_id +
	// deployment_id, then a re-read under the lock to confirm
	// state hasn't moved.
	//
	// Review finding #4: the original shape returned nil on
	// any InstanceByID error so the gRPC handler's
	// `errors.Is(err, state.ErrNotFound)` mapping was
	// unreachable — the handler always saw nil and replied
	// Ok=true. The fix returns the read error so the handler
	// can map NotFound → codes.NotFound and Internal →
	// codes.Internal. Neither a missing row nor a read failure establishes
	// that the guest is gone, so both preserve admission ownership.
	fresh, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		// Pass the typed error through with operation context
		// (pkg/api/errors.go convention: %w + op string). The
		// gRPC handler at scheddgrpc/server.go::ReportWorkloadOOM
		// maps state.ErrNotFound → codes.NotFound and any other
		// error → codes.Internal.
		return fmt.Errorf("DestroyForWorkloadOOMFailure: initial read instance %s: %w", instanceID, err)
	}
	appID := fresh.AppID
	deploymentID := fresh.DeploymentID
	// A single-workload guest has no in-guest memory cap and reports
	// plan 0; its plan RAM is the instance's (ADR-121 amendment).
	if planMB <= 0 {
		planMB = fresh.RAMMB
	}

	// Acquire the app lock so a parallel Wake / Park for the
	// same app observes a consistent state. Mirrors the comment
	// on DestroyForLivenessFailure.
	release := e.lockApp(appID)
	defer release()

	// Re-read under the lock for the state-machine check.
	freshLocked, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return fmt.Errorf("DestroyForWorkloadOOMFailure: locked read instance %s: %w", instanceID, err)
	}
	if err := ValidateFailureReportSource(ctx, freshLocked); err != nil {
		return err
	}
	if state.State(freshLocked.State) != state.StateRunning {
		// Another operation owns the new state and any resident capacity.
		// Return the wire's idempotent no-op without releasing its reservation.
		return nil
	}

	// Eagerly mark the deployment's latest snapshot stale so the
	// next Wake cold-boots. ADR-005 invariant — a workload that
	// OOM'd at the plan cap may have a snap that encoded the
	// same blast radius; the next cold boot is a fresh chance.
	// Both warm + init tiers are flipped (mirrors the liveness
	// path). Only the first kill in the OOM window does it, and
	// repeated kills back off the deployment's wakes (bug hunt H34).
	staleSnapshots, backingOff := e.oomBackoff.record(deploymentID, time.Now())
	if backingOff {
		e.log.Warn("workload_oom: repeated OOM kills; backing off wakes",
			"instance", instanceID, "deployment_id", deploymentID,
			"kills", api.WorkloadOOMBackoffKills, "window", api.WorkloadOOMBackoffWindow)
	}
	for _, tier := range []string{state.SnapshotTierWarm, state.SnapshotTierInit} {
		if !staleSnapshots {
			break
		}
		// Every CPU platform's row (ADR-20261024225612 amendment 1).
		rows, terr := state.LiveSnapshotsForTier(ctx, e.store, deploymentID, tier)
		if terr != nil {
			continue
		}
		for _, snap := range rows {
			if err := e.store.MarkSnapshotStale(ctx, snap.ID); err != nil {
				e.log.Warn("workload_oom: mark snapshot stale", "instance", instanceID, "snap_id", snap.ID, "tier", tier, "err", err)
			}
		}
	}

	// Reset the idle timer on the destroyed instance so the
	// replacement cold-boot instance's idle budget starts fresh.
	now := time.Now().UTC()
	if _, terr := e.store.TouchInstancesLastSeen(ctx, []state.InstanceTouch{
		{InstanceID: instanceID, LastRequest: now},
	}); terr != nil {
		e.log.Warn("workload_oom: touch instances last seen", "instance", instanceID, "err", terr)
	}

	// The workload's OOM does not prove that Firecracker and its resources
	// are gone. Retain RUNNING and admission until teardown is confirmed.
	if err := e.timedDestroy(ctx, freshLocked.NodeID, instanceID, 5*time.Second); err != nil {
		return fmt.Errorf("sched: workload_oom: destroy instance %s: %w", instanceID, err)
	}
	e.ledger.Release(instanceID)
	failDeployment := false
	if deploymentID != "" {
		dep, derr := e.store.DeploymentByID(ctx, deploymentID)
		if derr != nil {
			// Unknown release state: keep it serving. The kill is
			// still recorded below and the instance is gone.
			e.log.Warn("workload_oom: read deployment", "instance", instanceID, "deployment_id", deploymentID, "err", derr)
		} else {
			failDeployment = oomFailsDeployment(dep)
		}
	}

	// Audit row (Cluster C / ADR-121). The audit kind is
	// `instances.workload_oom_failed` so the customer's
	// `GET /v1/audit-events?kind_prefix=instances.workload_*`
	// filter surfaces it; the data JSON carries the observed
	// (peak_mb, plan_mb) payload for the operator dashboard.
	//
	// Review finding #7: the previous shape emitted TWO
	// audit rows per OOM — this typed event AND the
	// transitionWithKind call below (which also writes
	// to audit_events via AppendEvent). The scheduler-side
	// dashboard panel subscribes to the typed event for
	// the rich payload (peak_mb, plan_mb); the customer's
	// `gregale audit` view was double-counting. The fix
	// keeps the typed event (it carries the rich payload) and
	// drops the transitionWithKind call in favor of the
	// direct state-write + SSE notify path. The state
	// transition is unchanged (RUNNING → STOPPED) but the
	// audit row is now exactly one.
	if e.events != nil {
		e.events.Emit(ctx, events.WorkloadOOMFailed{
			EmitAt:           now,
			InstanceID:       instanceID,
			AppID:            appID,
			DeploymentID:     deploymentID,
			PeakMB:           peakMB,
			PlanMB:           planMB,
			DeploymentFailed: failDeployment,
		})
	}
	e.linkOOMProfileCapture(ctx, appID, instanceID, now, peakMB, planMB)

	// RUNNING → STOPPED — state transition without a
	// second audit row. UpdateInstanceStateToTerminal
	// stamps terminal_at on the same UPDATE so the §17
	// retention sweep has a correct age anchor (see the
	// comment on transitionWithKind at engine.go:5393-5398
	// for the terminal-state column rationale). The SSE
	// notification goes through emitInstanceChanged so
	// subscribers see the column flip on the dashboard.
	if err := e.store.UpdateInstanceStateToTerminal(ctx, instanceID, string(state.StateStopped), now); err != nil {
		e.log.Warn("workload_oom: write terminal state",
			"instance", instanceID, "err", err)
	}
	e.releaseHostPortLeases(ctx, freshLocked.NodeID, instanceID)
	e.emitInstanceChanged(ctx, instanceID, appID, state.StateStopped, "") // wake_id already on the row; the direct-write path doesn't re-load it.
	if freshLocked.Mode == string(state.InstanceModeService) {
		e.scheduleServiceReconcile(ctx, deploymentID)
	} else if freshLocked.Mode == string(state.InstanceModeWorker) {
		e.scheduleWorkerReconcile(ctx, deploymentID)
	}

	// Counter emission. Cardinality bounds match LivenessRestarts.
	// Empty tuples are collapsed to "unknown" inside the metrics
	// accessor.
	if e.ops != nil {
		e.ops.WorkloadOOMKills(appID, deploymentID).Inc()
	}

	// Error-explanations cluster (spec §6.4 amendment 2,
	// Cluster C / ADR-121): stamp the deployment as failed with
	// CodeAppRuntimeOOM + the whycopy Observed payload (peakMB
	// + planMB). The customer-facing surface is unified with the
	// rest of the cluster: `gregale inspect <slug> --errors` +
	// the dashboard's `.error-explanation` section + the
	// catalogue's Hint/Why/Fix pick up the same prose.
	//
	// Only before the release is fully live (ADR-121 amendment):
	// failing a live release moves its traffic away, or takes the
	// app offline when there is no fallback, over one memory spike.
	// A live release keeps serving; the debugger reads the event.
	if failDeployment {
		problem := &api.Problem{
			Code:   api.CodeAppRuntimeOOM,
			Status: 422,
			Title:  "Container out of memory",
		}
		_ = whycopy.Decorate(problem, api.CodeAppRuntimeOOM,
			struct{ PeakMB, PlanMB int }{PeakMB: peakMB, PlanMB: planMB})
		if _, terr := e.store.SetDeploymentFailedEx(ctx,
			deploymentID,
			api.CodeAppRuntimeOOM,
			fmt.Sprintf("cgroup OOM-kill fired at %d MB (plan cap %d MB)", peakMB, planMB),
			problem.Hint, problem.Why, problem.Fix, nil); terr != nil {
			e.log.Warn("workload_oom: stamp deployment failed",
				"instance", instanceID, "deployment_id", deploymentID, "err", terr)
		}
	}
	return nil
}

// oomFailsDeployment reports whether an OOM kill of one of a deployment's
// instances fails the deployment (ADR-121 amendment): while it is not live
// yet, or live but still rolling out (a canary ladder, or a service handoff
// with no ladder). A live release that has finished rolling out keeps
// serving, and a failed, superseded or cancelled one is already out of
// service. A live 'pending' row without a ladder is a release that predates
// rollout tracking, which the safedeploy orchestrator completes on its next
// tick; it counts as rolled out.
func oomFailsDeployment(d state.Deployment) bool {
	switch d.Status {
	case state.DeployLive:
		switch d.RolloutState {
		case "rolling_out":
			return true
		case "pending":
			return d.CanaryTotalSteps > 0 && d.CanaryStep < d.CanaryTotalSteps
		default:
			return false
		}
	case state.DeployPending, state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting:
		return true
	default:
		return false
	}
}

// ParkDeployment is the liveness-window-exhausted stop path
// (issue #554 / ADR-078). It flips the parent app's status to
// `evicted_cold` (the only non-active, non-deleted app.status
// value the apps.status CHECK allows), so subsequent Wakes are
// rejected at the wake gate. It also emits the
// `instances.parked_liveness_exhausted` audit row with the
// deployment id as the subject so operators can grep
// `kind_prefix=instances.parked_liveness_*`.
//
// The method is idempotent: a re-call on an already-evicted_cold
// app is a no-op (UpdateApp returns the unchanged row). The
// audit row is emitted on every call so a customer who triggers
// the gate twice (e.g. across schedd restarts that lose the
// in-memory window) gets a row per event; the
// kind_prefix=instances.parked_liveness_exhausted filter still
// surfaces the latest.
//
// `reason` is a closed-set label, today only "liveness_exhausted";
// future stop-the-traffic paths (e.g. spec §17 retention) may
// reuse this method. AC #3 follow-up (issue #554 / ADR-079): the
// per-deployment `deployments.parked_reason` + `parked_at` columns
// from migration 00157 are stamped here BEFORE the apps.status
// flip so a re-stamp on a schedd crash loop does not re-paint
// the timestamp (SetDeploymentParked is idempotent — see
// pkg/state/pgstore.go). The audit row remains the durable
// source of truth.
func (e *Engine) ParkDeployment(ctx context.Context, deploymentID, reason string) error {
	if deploymentID == "" {
		return fmt.Errorf("sched: ParkDeployment: empty deploymentID")
	}
	// Closed-set guard (issue #554 follow-up): the
	// deployments.parked_reason CHECK constraint accepts only
	// {liveness_exhausted, lifecycle_park, admin_park}. A stray
	// value would surface as a Postgres 23514 at the SQL layer
	// and be silently warn-logged by SetDeploymentParked's
	// caller — operators would see an evicted_cold app with no
	// parked_reason on the wire. Fail fast here so the bug
	// surfaces during dev, not in prod.
	pr := state.ParkReason(reason)
	if !pr.IsValid() {
		return fmt.Errorf("sched: ParkDeployment: deployment %s: invalid reason %q (want one of liveness_exhausted, lifecycle_park, admin_park)", deploymentID, reason)
	}
	// Resolve the parent app so we can flip apps.status. The
	// state store is the single source of truth for the
	// deployment → app mapping.
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		return fmt.Errorf("sched: ParkDeployment: deployment %s: %w", deploymentID, err)
	}
	appID := dep.AppID

	// AC #3 wire: stamp the per-deployment parked_reason +
	// parked_at columns so the apid GET /v1/apps/{slug}
	// surface can render `parked_deployment: { id,
	// parked_reason, parked_at }`. Idempotent — a re-stamp on
	// a schedd crash loop is a no-op. Best-effort: a failure
	// here logs a warning but does NOT fail the park, because
	// the audit row (below) is the durable source of truth.
	if err := e.store.SetDeploymentParked(ctx, deploymentID, reason, time.Now().UTC()); err != nil {
		e.log.Warn("liveness: stamp deployment parked failed", "deployment", deploymentID, "err", err)
	}

	evicted := state.AppStatus("evicted_cold")
	if _, err := e.store.UpdateApp(ctx, appID, state.UpdateAppParams{
		Status: &evicted,
	}); err != nil {
		return fmt.Errorf("sched: ParkDeployment: update app %s status=evicted_cold: %w", appID, err)
	}
	// Emit the audit row + events event. Subject = deploymentID
	// (not appID) so the dashboard's "this deployment's history"
	// filter surfaces it; the data JSON carries the appID for
	// the cross-cutting ops view.
	data, err := json.Marshal(map[string]any{
		"app":           appID,
		"deployment":    deploymentID,
		"reason":        reason,
		"now":           time.Now().UTC().Format(time.RFC3339Nano),
		"window_recent": e.livenessWindow.recent(deploymentID, time.Now()),
	})
	if err != nil {
		e.log.Warn("liveness: marshal parked audit", "err", err)
	} else {
		subject := deploymentID
		if err := e.store.AppendEvent(ctx, "schedd", "instances.parked_liveness_exhausted", &subject, data); err != nil {
			e.log.Warn("liveness: parked audit write failed", "deployment", deploymentID, "err", err)
		}
	}
	if e.events != nil {
		e.events.Emit(ctx, events.ParkedLivenessExhausted{
			EmitAt:       time.Now().UTC(),
			AppID:        appID,
			DeploymentID: deploymentID,
			ParkedReason: reason,
		})
	}
	return nil
}

// transition validates and applies one instance state change, then emits
// instance_changed. An illegal edge is logged and dropped rather than written —
// schedd must never persist an impossible transition (spec §6.1).
//
// Commit 4 also writes the events audit-log row (spec §6.1: "every
// transition is an events row"). The events write is best-effort —
// the state row is the source of truth, the events table is audit.
// A failure here logs a warning and increments the
// events_write_failures counter; the transition itself still
// succeeded.
//
// `reason` is an opaque label for the cause ("watchdog_timeout",
// "wake_boot_error", …) carried in the events row's data payload.
// The default kind is "state_transition" — the only other kind
// reserved today is "watchdog_timeout" (set by KillStuck).
func (e *Engine) transition(ctx context.Context, instanceID, appID string, to state.State) {
	e.transitionWithKind(ctx, instanceID, appID, to, "state_transition", "")
}

// rollbackAdmittedInstance closes the small window between ledger admission
// and boot-spec construction. Secret-resolution failures are deterministic
// input errors, not watchdog work: release the RAM reservation immediately
// and leave an auditable terminal row so the next wake cannot count the
// abandoned instance as live.
func (e *Engine) rollbackAdmittedInstance(ctx context.Context, instanceID, appID, reason string) {
	e.ledger.Release(instanceID)
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	e.transitionWithKind(cleanupCtx, instanceID, appID, state.StateFailed, "wake_boot_error", reason)
}

// transitionWithKind is the audit-log-emitting variant of transition.
// Callers that need a non-default kind (Wake's "wake_boot_error" path,
// KillStuck's "watchdog_timeout", snapshotAndPark's "park_snapshot_error")
// go through here. The transition body itself is unchanged from
// transition() — only the appended events row differs.
// transitionWithKindCAS is the CAS-aware sibling of transitionWithKind,
// added by ADR-137 follow-up / fix #5. It performs the same
// load → validate edge → write → audit-log flow but returns
// (ok, error) so race-losers can suppress their metric / event
// emission. ok=true means the state write landed AND the
// from→to edge was legal AND the row existed; ok=false means the
// row wasn't found, the edge was refused, or the write failed
// (the error distinguishes the failure shape).
//
// Used by callers that race with peers on the same row —
// Engine.RecreateInstance is the load-bearing one (the recovery
// arbiter and the deadnode reconciler can both target the same
// stranded row; the loser must not double-count).
func (e *Engine) transitionWithKindCAS(ctx context.Context, instanceID, appID string, to state.State, kind, reason string) (bool, error) {
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		return false, err
	}
	from := state.State(ins.State)
	if from == to {
		return false, nil // benign no-op (idempotent re-entry); not a CAS win
	}
	if !state.CanTransition(from, to) {
		e.log.Error("transition: illegal edge refused", "instance", instanceID, "from", from, "to", to)
		return false, nil
	}
	if to == state.StateStopped || to == state.StateFailed {
		if err := e.store.UpdateInstanceStateToTerminal(ctx, instanceID, string(to), time.Now().UTC()); err != nil {
			return false, err
		}
	} else if err := updateInstanceStateCAS(ctx, e.store, instanceID, string(from), string(to)); err != nil {
		return false, err
	}
	if to == state.StateParked || to == state.StateStopped || to == state.StateFailed {
		e.releaseHostPortLeases(ctx, ins.NodeID, instanceID)
	}
	e.recordCommittedInstanceTransition(ctx, ins, from, to, appID, kind, reason)
	// Recovery recreates use this CAS-aware transition to park a service
	// replica whose source node is gone. The ordinary transition helper does
	// not reconcile intentional PARKED edges, so retain this recovery-only
	// desired-count notification here.
	if to == state.StateParked && ins.Mode == string(state.InstanceModeService) {
		e.scheduleServiceReconcile(ctx, ins.DeploymentID)
	}
	// Recovery parking can leave a worker pool below its target. Submit
	// through the same bounded reconciler as the durable safety sweep.
	if to == state.StateParked && ins.Mode == string(state.InstanceModeWorker) {
		e.scheduleWorkerAppReconcile(ctx, appID)
	}
	return true, nil
}

// updateInstanceStateCAS is kept behind the state.Store interface so the
// recovery primitive cannot silently fall back to an unconditional write.
// Both production stores implement this method; the explicit assertion also
// makes a partially wired test/store fail closed instead of reintroducing the
// load-then-write race this helper exists to close.
func updateInstanceStateCAS(ctx context.Context, store state.Store, instanceID, expectedState, nextState string) error {
	return store.UpdateInstanceStateIf(ctx, instanceID, expectedState, nextState)
}

func (e *Engine) transitionWithKind(ctx context.Context, instanceID, appID string, to state.State, kind, reason string) {
	ins, err := e.store.InstanceByID(ctx, instanceID)
	if err != nil {
		e.log.Warn("transition: load instance", "instance", instanceID, "to", to, "err", err)
		return
	}
	from := state.State(ins.State)
	if from == to {
		return
	}
	if !state.CanTransition(from, to) {
		e.log.Error("transition: illegal edge refused", "instance", instanceID, "from", from, "to", to)
		return
	}
	// Terminal transitions ({STOPPED, FAILED}) stamp terminal_at on the
	// same UPDATE so the §17 retention sweep has a correct age anchor
	// (PR #74). started_at means "row creation" and parked_at is
	// overloaded, so neither is right for a STOPPED row whose vmmd
	// boot succeeded days earlier. Non-terminal transitions keep the
	// single-column UPDATE.
	if to == state.StateStopped || to == state.StateFailed {
		if err := e.store.UpdateInstanceStateToTerminal(ctx, instanceID, string(to), time.Now().UTC()); err != nil {
			e.log.Warn("transition: write terminal", "instance", instanceID, "to", to, "err", err)
			return
		}
	} else if err := e.store.UpdateInstanceState(ctx, instanceID, string(to)); err != nil {
		e.log.Warn("transition: write", "instance", instanceID, "to", to, "err", err)
		return
	}
	if to == state.StateParked || to == state.StateStopped || to == state.StateFailed {
		e.releaseHostPortLeases(ctx, ins.NodeID, instanceID)
	}
	e.recordCommittedInstanceTransition(ctx, ins, from, to, appID, kind, reason)
}

// recordCommittedInstanceTransition runs the notification, reconciliation,
// and audit side effects after the caller has committed a legal state edge.
// Keeping these effects separate from the state write lets Wake publish its
// runtime identity and RUNNING state with one store CAS while preserving the
// same observable transition contract as transitionWithKind.
func (e *Engine) recordCommittedInstanceTransition(ctx context.Context, ins state.Instance, from, to state.State, appID, kind, reason string) {
	e.emitInstanceChanged(ctx, ins.ID, appID, to, ins.WakeID, ins.NodeID)
	e.reconcileAfterInstanceTransition(ctx, ins, to)
	e.appendInstanceTransitionEvent(ctx, ins, from, to, kind, reason)
}

// reconcileAfterInstanceTransition restores service and worker allocations
// after a committed edge. Worker retry deadlines and failure counts are
// completed by the durable app reconciliation, rather than individual replicas.
func (e *Engine) reconcileAfterInstanceTransition(ctx context.Context, ins state.Instance, to state.State) {
	switch {
	case (to == state.StateRunning || to == state.StateStopped || to == state.StateFailed) &&
		ins.Mode == string(state.InstanceModeService):
		e.scheduleServiceReconcile(ctx, ins.DeploymentID)
	case to == state.StateFailed && ins.Mode == string(state.InstanceModeWorker):
		e.scheduleWorkerAppReconcile(ctx, ins.AppID)
	}
}

func (e *Engine) appendInstanceTransitionEvent(ctx context.Context, ins state.Instance, from, to state.State, kind, reason string) {
	// Audit-log emission (spec §6.1). Best-effort: a failure logs
	// and counts, never rolls back the transition. The state row is
	// the source of truth; this is observation.
	subject := ins.ID
	if err := e.store.AppendEvent(ctx, "schedd", kind, &subject, instanceTransitionEventData(from, to, reason)); err != nil {
		e.log.Warn("transition: append event", "instance", ins.ID, "from", from, "to", to, "kind", kind, "err", err)
		if e.ops != nil {
			e.ops.EventsWriteFailures().Inc()
		}
	}
}

func (e *Engine) emitInstanceChanged(ctx context.Context, instanceID, appID string, st state.State, wakeID string, nodeIDs ...string) {
	if e.notif == nil {
		return
	}
	// transitionWithKind (the audit-log caller) loads wakeID from the row
	// before emitting so every state-transition event carries the wake_id the
	// row currently has; Wake and Prime pass the value they minted.
	payload := instanceChangedPayload(instanceID, appID, st, wakeID, nodeIDs...)
	if err := e.notif.Notify(ctx, db.NotifyInstanceChanged, payload); err != nil {
		e.log.Warn("emit instance_changed", "instance", instanceID, "wake_id", logsanitize.Field(wakeID), "err", err)
	}
}

// emitSnapshotWritten publishes the snapshot_written payload imaged
// consumes to record a row in the snapshots table. The tier argument
// (issue #470 / PR A / ADR-055) lets the same payload carry
// tier="warm" when the engine captured a warm snapshot and tier="init"
// for the legacy cold capture. imaged's subscriber reads the field
// from the JSON and writes the matching snapshots.tier column. The base-image
// generation is part of the same publication contract: HTTP/2 and gRPC wakes
// reject snapshots produced by a different guest runner generation.
type warmPromotionEvidence struct {
	MinRequests   int
	MinMs         int
	RequestCount  int64
	ReadyToParkMs int64
}

func (e *Engine) emitSnapshotWritten(ctx context.Context, sourceInstanceID string, sourceStartedAt time.Time, deploymentID, nodeID, vmstatePath, storageKey string, b SnapshotBytes, tier string, promotion *warmPromotionEvidence) {
	if e.notif == nil {
		return
	}
	payload := e.snapshotWrittenPayload(ctx, sourceInstanceID, sourceStartedAt, deploymentID, nodeID, vmstatePath, storageKey, b, tier, promotion)
	if err := e.notif.Notify(ctx, db.NotifySnapshotWritten, string(payload)); err != nil {
		e.log.Warn("emit snapshot_written", "deployment", deploymentID, "tier", tier, "err", err)
		return
	}
	if err := e.ClearSnapshotBackoff(ctx, deploymentID); err != nil {
		e.log.Warn("emit snapshot_written: clear snapshot backoff", "deployment", deploymentID, "err", err)
	}
}

func (e *Engine) snapshotWrittenPayload(ctx context.Context, sourceInstanceID string, sourceStartedAt time.Time, deploymentID, nodeID, vmstatePath, storageKey string, b SnapshotBytes, tier string, promotion *warmPromotionEvidence) []byte {
	if tier == "" {
		tier = state.SnapshotTierInit
	}
	fields := map[string]any{
		"deployment_id":      deploymentID,
		"source_instance_id": sourceInstanceID,
		"source_started_at":  sourceStartedAt,
		"node_id":            nodeID,
		"vmstate_path":       vmstatePath,
		"storage_key":        storageKey,
		"mem_bytes":          b.MemBytes,
		"vmstate_bytes":      b.VMStateBytes,
		"stored_bytes":       b.StoredBytes,
		"fc_version":         e.fcVer,
		"base_image_version": fcvm.FAAS_BASE_IMAGE_VERSION,
		"tier":               tier,
	}
	// ADR-20261024225612: the snapshot carries the capturing node's CPU
	// identity so a later wake restores it only where that CPU state runs.
	if cpuTemplate, cpuModel := e.nodeCPUIdentity(ctx, nodeID); cpuTemplate != "" || cpuModel != "" {
		fields["cpu_template"] = cpuTemplate
		fields["cpu_model"] = cpuModel
	}
	if promotion != nil {
		fields["warm_min_requests"] = promotion.MinRequests
		fields["warm_min_ms"] = promotion.MinMs
		fields["request_count"] = promotion.RequestCount
		fields["framework_ready_to_park_ms"] = promotion.ReadyToParkMs
	}
	if b.CaptureToken != "" {
		fields["application_standard_capture_token"] = b.CaptureToken
	}
	if len(b.SealedKey) > 0 {
		// ADR-20261110210000 slice 3d-3: the capture key, sealed to the
		// capture recipient (ciphertext, base64 in JSON).
		fields["sealed_key"] = b.SealedKey
		fields["sealed_capture_id"] = b.SealCaptureID
	}
	payload, _ := json.Marshal(fields)
	return payload
}

// emitDeploymentReady hands non-snapshot deployment activation back to
// imaged. imaged owns the live transition; schedd only supplies readiness
// evidence. Worker evidence is a RUNNING instance id, while job activation is
// artifact-only and deliberately omits one.
func (e *Engine) emitDeploymentReady(ctx context.Context, deploymentID, executionMode, instanceID, noSnapshotReason string) error {
	if e.notif == nil {
		return errors.New("sched: deployment_ready notifier is not configured")
	}
	payload := deploymentReadyPayload(deploymentID, executionMode, instanceID, noSnapshotReason)
	if err := e.notif.Notify(ctx, db.NotifyDeploymentReady, string(payload)); err != nil {
		return fmt.Errorf("sched: emit deployment_ready for %s: %w", deploymentID, err)
	}
	return nil
}

func deploymentReadyPayload(deploymentID, executionMode, instanceID, noSnapshotReason string) []byte {
	payload, _ := json.Marshal(struct {
		DeploymentID     string `json:"deployment_id"`
		ExecutionMode    string `json:"execution_mode"`
		InstanceID       string `json:"instance_id,omitempty"`
		NoSnapshotReason string `json:"no_snapshot_reason,omitempty"`
	}{DeploymentID: deploymentID, ExecutionMode: executionMode, InstanceID: instanceID, NoSnapshotReason: noSnapshotReason})
	return payload
}

// wakeOutcome is the discrete result of the wake-gate consult
// (PR-C, issue #462). admitAndDispatch consults admitGate before
// any work that touches the ledger or the instances table; the
// caller routes on the result.
type wakeOutcome int

const (
	wakeAdmit wakeOutcome = iota
	wakeRejectAtCap
	wakeCooldownHeld
	wakeMinFloorAlready
	// wakeOverageCapReached (issue #561): accounts.overage_cap_cents
	// is set and the current-month overage cents met/exceeded the
	// cap. The customer's deliberate budget is blocking us, NOT
	// the per-app concurrency / cooldown / min-floor shape. Caller
	// returns `*api.Problem{Code: CodeAdmissionRefused}` (HTTP 402)
	// from Engine.Wake and WakeResult{AtCapacity: true} from
	// Engine.AdmitInstance (same shape as wakeRejectAtCap). Lives
	// AFTER wakeMinFloorAlready in the enum value list because the
	// scheduler preserves source order for test-pin stability.
	wakeOverageCapReached
)

// admitGate (PR-C, issue #462) is the single decision site for
// the wake-gate outcome metric on the per-app admission
// pre-flight. Called by admitAndDispatch BEFORE the ledger check
// and the instances INSERT. It stamps the wake-gate outcome to
// schedd_scale_up_decisions_total{outcome=...} via the shared
// *wire.OpsMetrics.
//
// Outcomes:
//
//   - wakeAdmit: per-app cap has headroom, no cooldown in effect,
//     and no min-floor collision. Caller proceeds to ledger.Admit
//     and instances INSERT. The caller stamps the original environment
//     after a successful insert (StampDeploymentScaleOut, best-effort).
//
//   - wakeRejectAtCap: per-app cap reached (Concurrency >= MaxConcur).
//     Caller short-circuits with no INSERT and returns AtCapacity=true
//     (AdmitInstance) or *api.Problem CodePlanLimitConcur (Wake).
//
//   - wakeCooldownHeld: now - original environment last_scale_out_at <
//     ScalingPolicy.ScaleOutCooldownS AND environment serving concurrency > 0.
//     Cold-start wakes (concurrency == 0) bypass cooldown — the
//     discriminator is load-bearing for the customer's "scale on
//     demand" use case. Caller short-circuits; the existing wake
//     surface returns *api.Problem CodePlanLimitConcur (the same
//     pre-PR-C shape). PR-D adds a dedicated CodeWaitForWarm RFC
//     7807 code and the customer-facing 503 surface.
//
//   - wakeMinFloorAlready: environment concurrency >= ScalingPolicy.MinInstances
//     AND a no-signal wake. Today this is the "wake arrived with
//     no inflight reading" branch — the targets trigger did not
//     enqueue this wake. Caller short-circuits with no INSERT.
//     Mostly informational for the dashboard "why didn't this
//     scale?" pane; PR-D will shape the wire surface.
//
//   - wakeOverageCapReached (issue #561): accounts.overage_cap_cents
//     is set and the current-month overage cents already meet or
//     exceed it. The OverageChecker seam returns OverageReached;
//     the gate returns via out-params the (obs, cap) cents so the
//     caller can lift them into `api.ErrAdmissionRefused(obs, cap)`
//     without re-reading the Engine. Distinct from wakeRejectAtCap
//     because (a) the trigger is account-scoped not per-app, (b) the
//     wire surface is CodeAdmissionRefused (HTTP 402 + Retry-After
//     intentionally omitted — the cap is a deliberate budget, not
//     back-pressure), and (c) live instances are parked by the
//     reaper's lifecycle reconcile, not by this gate (ADR-1162:
//     Engine.appMustPark). Caller short-circuits with no INSERT and
//     emits the audit row overage.cap_reached via the checker's
//     RecordReached (UTC-day deduped).
//
// The signature returns (wakeOutcome, observedCents, capCents) so
// the overage cents ride on the stack from the gate to the
// switch in admitAndDispatch. The earlier shape stashed them on
// Engine fields, which under -race serialised with multiple
// goroutines hitting the cap-reached branch against the same
// account (TestProperty_EngineWake_OverageCapReached). The
// out-params keep the lock-drop invariant documented at
// engine.go:172-203 (release the per-app lock before reading the
// cached values).
//
// PR-A: a final bool — atCapacity — is computed under the same
// Phase 2 lock. It is true ONLY on the wakeAdmit branch when the
// pre-admit ledger reading is maxConc-1 (i.e. this admit pushes the
// ledger to maxConc). Reject branches always return false (no
// BootStarted row is emitted on rejection, so the value is moot).
// Computed alongside `concurrency` to keep the lock footprint the
// same — no extra ledger / Postgres read.
func effectiveMaxConcurrency(app state.App, limits api.Limits) int {
	if app.MaxConcurrency <= 0 || app.MaxConcurrency > limits.MaxConcurrency {
		return limits.MaxConcurrency
	}
	return app.MaxConcurrency
}

// effectivePerInstanceConcurrency is how many requests one instance of app
// absorbs: its declared scaling_policy.per_instance_concurrency, or the
// plan's concurrency_per_vm (ADR-20261022203523). Wake fan-out and the
// in-flight scale-in floor divide demand by it, matching the gateway's gate.
// vmmRequestConcurrency is the per-instance limit schedd sends vmmd's HTTP
// admission (ADR-20261101215228): 0 while runtime config sets no request
// limit, so vmmd keeps the plan bound; else the app's declaration up to the
// maximum, or the maximum. vmmd admits from every gateway at once, so an app
// without a declaration gets the maximum there, not the default the gateways
// apply.
func vmmRequestConcurrency(app state.App, limits api.Limits) int32 {
	rc := api.CurrentRequestConcurrency()
	if !rc.Set() {
		return 0
	}
	bound := rc.Bound(limits)
	if app.ScalingPolicy != nil && app.ScalingPolicy.PerInstanceConcurrency > 0 {
		return int32(min(app.ScalingPolicy.PerInstanceConcurrency, bound)) //nolint:gosec // bounded by api.AppRequestConcurrencyBound
	}
	return int32(bound) //nolint:gosec // bounded by api.AppRequestConcurrencyBound
}

func effectivePerInstanceConcurrency(app state.App, limits api.Limits) int {
	requested := 0
	if app.ScalingPolicy != nil {
		requested = app.ScalingPolicy.PerInstanceConcurrency
	}
	return limits.PerInstanceConcurrency(requested)
}

// rolloutGrantAppliesForEnvironment permits a new revision alongside serving
// replicas of the same original environment. Sibling stages cannot grant it.
// Legacy unpinned production participates in its pinned production rollout.
func (e *Engine) rolloutGrantAppliesForEnvironment(appID, deploymentID, environmentKey string, production bool) bool {
	if deploymentID == "" || e.ledger == nil {
		return false
	}
	return e.ledger.servingEnvironmentConcurrency(appID, environmentKey, production) > e.ledger.ConcurrencyForDeployment(appID, deploymentID)
}

// wakeServingCapacity applies the environment ceiling and shared plan budget
// with the same scoped rollout prerequisite used by the final ledger admission.
func (e *Engine) wakeServingCapacity(app state.App, limits api.Limits, deploymentID, environmentKey string, production bool) servingCapacity {
	return e.ledger.servingCapacity(app.ID, environmentKey, production, effectiveMaxConcurrency(app, limits), limits,
		e.rolloutGrantAppliesForEnvironment(app.ID, deploymentID, environmentKey, production))
}

func (e *Engine) admitGate(ctx context.Context, app *state.App, limits api.Limits, deploymentID string, scopes ...string) (wakeOutcome, int64, int64, int, bool) {
	environmentKey, production := "", true
	if len(scopes) > 0 && !reaperProductionScope(scopes[0]) {
		selected, err := e.resolveWakeEnvironmentForDeployment(WithScope(ctx, scopes[0]), app.ID, app, deploymentID)
		if err != nil {
			return wakeRejectAtCap, 0, 0, 0, false
		}
		environmentKey, production = runtimeEnvironmentAdmissionKey(selected.owner.Scope, selected.owner.EnvironmentID), reaperProductionScope(selected.owner.Scope)
	}
	outcome, observedCents, capCents, concurrency, full, _ := e.admitGateForEnvironment(ctx, app, limits, deploymentID, environmentKey, production)
	return outcome, observedCents, capCents, concurrency, full
}

func (e *Engine) admitGateForEnvironment(ctx context.Context, app *state.App, limits api.Limits, deploymentID, environmentKey string, production bool) (wakeOutcome, int64, int64, int, bool, int) {
	capacity := e.wakeServingCapacity(*app, limits, deploymentID, environmentKey, production)
	concurrency := capacity.concurrency
	// Mirror admission.go:149-152: apps created via store.CreateApp
	// without a subsequent UpdateApp leave MaxConcurrency at 0.
	// Clamp against the plan ceiling so legacy / pre-PR-A apps still
	// admit normally. Without the clamp, an app with MaxConcurrency=0
	// would always return wakeRejectAtCap and every wake would 429.
	//
	// ADR-199 / ADR-590: a rollout adds one slot while a
	// second deployment is coming up alongside the one already serving, so
	// a canary can overlap two revisions on a plan whose cap equals its
	// steady-state instance count (Free = 1).
	if limit, have, refused := capacity.refusal(); refused {
		if e.ops != nil {
			e.ops.ObserveScaleUp(app.ID, "reject_at_cap")
		}
		return wakeRejectAtCap, 0, 0, have, false, limit
	}
	if !isScaleOutBurstContinuation(ctx) && !isWakeFailoverAlternate(ctx) && e.isOnScaleOutCooldown(app, concurrency) {
		if e.ops != nil {
			e.ops.ObserveScaleUp(app.ID, "cooldown_held")
		}
		return wakeCooldownHeld, 0, 0, concurrency, false, capacity.limit
	}
	if e.atMinFloorWithNoSignal(app, concurrency) {
		if e.ops != nil {
			e.ops.ObserveScaleUp(app.ID, "min_floor_already")
		}
		return wakeMinFloorAlready, 0, 0, concurrency, false, capacity.limit
	}
	// Issue #561: spend cap pause-workload.
	if reached, observedCents, capCents := e.admitSpendCap(ctx, app); reached {
		return wakeOverageCapReached, observedCents, capCents, concurrency, false, capacity.limit
	}
	return wakeAdmit, 0, 0, concurrency, capacity.fullAfterAdmission(), capacity.limit
}

// admitSpendCap is the admission-side spend-cap decision shared by the
// request gate and the explicit-deployment path (ADR-1162). Nil checker
// tolerates legacy fixtures. The audit row is emitted here because the
// admission decision is the only site that observes the refusal;
// pkg/sched/loop.go `reaper_scale_down` is the precedent for
// engine-initiated audit writes.
func (e *Engine) admitSpendCap(ctx context.Context, app *state.App) (bool, int64, int64) {
	if e.overage == nil {
		return false, 0, 0
	}
	subject := e.spendCapSubject(ctx, *app)
	status, observedCents, capCents, _ := e.overage.Check(ctx, subject)
	if status != OverageReached {
		return false, 0, 0
	}
	if e.ops != nil {
		e.ops.ObserveScaleUp(app.ID, "overage_cap_reached")
	}
	e.overage.RecordReached(ctx, subject, observedCents, capCents)
	return true, observedCents, capCents
}

// spendCapReached reports whether the account's monthly spend cap is
// reached, without the admission metric or audit side effects. Lifecycle
// reconcilers use it to park live capacity and stop refilling warm pools
// (ADR-1162). Fails open like OverageChecker.Check.
func (e *Engine) spendCapReached(ctx context.Context, accountID string) bool {
	if e.overage == nil || accountID == "" {
		return false
	}
	status, _, _, _ := e.overage.Check(ctx, accountID)
	return status == OverageReached
}

// isOnScaleOutCooldown (PR-C, issue #462) returns true when
// (a) the resolved environment LastScaleOutAt is non-NIL,
// (b) environment serving concurrency > 0, and (c) the stamp is within ScaleOutCooldownS.
//
// The environment concurrency > 0 discriminator is load-bearing: it lets a
// cold start (zero concurrency) bypass cooldown even when
// the environment's LastScaleOutAt is freshly stamped. Without this check, a
// request-driven wake would always hit cooldown and defeat the
// customer's "rate-limit scale-outs" use case. The "stamp
// missed" direction (LastScaleOutAt == nil → bypass) is safe —
// the wake proceeds normally.
//
// When ScalingPolicy is nil OR ScaleOutCooldownS == 0, the customer
// has not opted into cooldown enforcement, so the branch does
// NOT fire — every existing wake proceeds to the ledger.
func (e *Engine) isOnScaleOutCooldown(app *state.App, concurrency int) bool {
	if concurrency == 0 {
		return false
	}
	if app.LastScaleOutAt == nil {
		return false
	}
	if app.ScalingPolicy == nil || app.ScalingPolicy.ScaleOutCooldownS <= 0 {
		return false
	}
	cooldown := time.Duration(app.ScalingPolicy.ScaleOutCooldownS) * time.Second
	return time.Since(*app.LastScaleOutAt) < cooldown
}

// atMinFloorWithNoSignal (PR-C, issue #462 / issue #557 ADR-071)
// returns true when the customer has opted into floor enforcement
// via ScalingPolicy.MinInstances (jsonb) AND the live concurrency
// has reached that floor. The "no signal" suffix captures the
// customer-facing semantic: a no-inflight-reading wake cannot push
// concurrency above the floor — the dashboard sees this as a no-op
// scale-out attempt.
//
// This gate does NOT read the legacy column (apps.min_instances).
// The legacy column is a reaper-side concern (don't park below
// the floor) plus a billing concern (ADR-060 floor-billed from t=0);
// the proactive wake direction is owned by pkg/sched/floor
// (ADR-071). Mixing the two here would block legitimate request-
// driven wakes on the floor, regressing the §4.3 burst semantics.
//
// When ScalingPolicy is nil OR MinInstances == 0, the customer has
// not opted into floor enforcement, so the branch does NOT fire —
// every existing wake proceeds to the ledger.
func (e *Engine) atMinFloorWithNoSignal(app *state.App, concurrency int) bool {
	if app.ScalingPolicy == nil {
		return false
	}
	if app.ScalingPolicy.MinInstances <= 0 {
		return false
	}
	return concurrency >= app.ScalingPolicy.MinInstances
}

// cooldownSRemaining (PR-D, issue #462) returns the seconds
// until the per-app scale-out cooldown expires. Bounded at 1
// (cooldownS <= 0 is treated as 1) so the wire always emits
// a non-zero hint. RFC 7231 §7.1.3 forbids 0/negative values;
// the bound is a load-bearing UX guarantee — clients that
// consult the header need a positive integer to back off
// correctly. Caller must have validated the stamp and
// concurrency preconditions (admitGate's wakeCooldownHeld).
func cooldownSRemaining(app *state.App, now time.Time) int {
	if app.LastScaleOutAt == nil {
		return 1
	}
	if app.ScalingPolicy == nil || app.ScalingPolicy.ScaleOutCooldownS <= 0 {
		return 1
	}
	cooldown := time.Duration(app.ScalingPolicy.ScaleOutCooldownS) * time.Second
	remaining := cooldown - now.Sub(*app.LastScaleOutAt)
	if remaining <= 0 {
		return 1
	}
	return int(remaining.Seconds())
}

// appLock is one app's serialisation lock. refs counts its holder and its
// waiters, under Engine.mu; the entry leaves Engine.appMu when it reaches
// zero, so the map holds only apps someone is working on (ADR
// 20261102160622). Every lock and unlock goes through lockApp, tryLockApp
// and unlockApp: a caller that kept the *appLock past its unlock could lock
// a mutex another caller no longer shares.
type appLock struct {
	mu   sync.Mutex
	refs int
}

func (e *Engine) lockApp(appID string) func() {
	e.appLockRef(appID).mu.Lock()
	return func() { e.unlockApp(appID) }
}

// tryLockApp locks appID's lock when it is free and reports whether it did.
func (e *Engine) tryLockApp(appID string) (func(), bool) {
	l := e.appLockRef(appID)
	if l.mu.TryLock() {
		return func() { e.unlockApp(appID) }, true
	}
	e.mu.Lock()
	e.dropAppLockRefLocked(appID, l)
	e.mu.Unlock()
	return nil, false
}

func (e *Engine) unlockApp(appID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	l := e.appMu[appID]
	if l == nil {
		panic("sched: unlock of an app lock nobody holds: " + appID)
	}
	l.mu.Unlock()
	e.dropAppLockRefLocked(appID, l)
}

// appLockRef returns appID's lock with a reference taken for the caller,
// creating it on first use.
func (e *Engine) appLockRef(appID string) *appLock {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.appMu == nil {
		e.appMu = map[string]*appLock{}
	}
	l := e.appMu[appID]
	if l == nil {
		l = &appLock{}
		e.appMu[appID] = l
	}
	l.refs++
	return l
}

// dropAppLockRefLocked releases a reference; the caller holds e.mu.
func (e *Engine) dropAppLockRefLocked(appID string, l *appLock) {
	l.refs--
	if l.refs <= 0 && e.appMu[appID] == l {
		delete(e.appMu, appID)
	}
}

// Ledger exposes the engine's admission ledger for the reaper's resident-RAM
// read and for daemon heartbeat logging.
func (e *Engine) Ledger() *NodeLedger { return e.ledger }

// Store exposes the engine's Store so the Loop can build the reaper's
// read-only instance snapshot and read crons.
func (e *Engine) Store() state.Store { return e.store }

// OwnerNodeID returns the Phase 2 / Gate A shard key this
// schedd owns, or "" for the legacy single-box posture. The
// Loop uses this to scope its per-tick reads (reaper, cron,
// scale-up) to apps this schedd is responsible for.
// RestartNotices are the planned vmmd restart notices this engine's
// placement reads, for the router and heartbeat to share.
func (e *Engine) RestartNotices() *RestartNotices { return e.restartNotices }

func (e *Engine) OwnerNodeID() string {
	if e == nil {
		return ""
	}
	return e.ownerNodeID
}

// Notifier returns the pg_notify notifier the engine writes through.
// nil-safe: returns a noop when the engine was wired without one
// (tests), so callers don't need to nil-check.
func (e *Engine) Notifier() Notifier {
	if e.notif == nil {
		return noopNotifier{}
	}
	return e.notif
}

// noopNotifier discards every notification. Tests use it; production
// always wires the real pgx-backed notifier in cmd/schedd.
type noopNotifier struct{}

func (noopNotifier) Notify(_ context.Context, _ string, _ string) error { return nil }

// PoolNotifier adapts a pgx pool to the Notifier interface (pg_notify). cmd/schedd
// wires one; the engine and tests depend only on the interface.
type PoolNotifier struct{ Pool *pgxpool.Pool }

func (p PoolNotifier) Notify(ctx context.Context, channel, payload string) error {
	return db.Notify(ctx, p.Pool, channel, payload)
}

// Subscribe exposes the acknowledgement side of a routing convergence
// barrier. It is deliberately optional rather than part of Notifier so
// notify-only test fakes and producers remain narrow.
func (p PoolNotifier) Subscribe(ctx context.Context, channels []string) (<-chan db.Notification, error) {
	return db.SubscribeWithReconnect(ctx, p.Pool, channels, slog.Default())
}

// StreamWarmHints (ADR-025 axis 4) is the push-side fanout for
// sticky-warm affinity. It subscribes to the engine's broadcaster
// and invokes sink for every WarmHintEvent until the context
// cancels. Returns nil on a clean shutdown (caller cancels); a
// non-nil sink error propagates so pkg/scheddgrpc.Server.
// StreamWarmHints can carry it back to the gateway caller.
//
// Implementation mirrors Engine.StreamAppLogs (logs.go:60) but
// inverts the channel direction — broadcaster → sink. One
// subscriber channel (buffered at 32, matching StreamAppLogs),
// one writer goroutine reads the channel and invokes the sink.
// The sink runs on the writer goroutine so the proto marshal is
// serialised with the gRPC Send on the scheddgrpc.Server side.
//
// nil broadcaster (a pre-axis-4 fixture that constructed Engine
// without going through NewEngine) is treated as a no-op stream:
// the method returns nil immediately. This keeps the existing
// test fixtures working without a panic — scheddgrpc.Server.
// StreamWarmHints still satisfies the SchedAPI interface, and a
// test that exercises the SchedAPI stub doesn't need the
// broadcaster.
func (e *Engine) StreamWarmHints(ctx context.Context, sink WarmHintSink) error {
	ticker := time.NewTicker(api.WarmHintHeartbeatInterval)
	defer ticker.Stop()
	return e.streamWarmHints(ctx, sink, ticker.C)
}

func (e *Engine) streamWarmHints(ctx context.Context, sink WarmHintSink, heartbeat <-chan time.Time) error {
	if e.warmBroadcaster == nil {
		// Pre-axis-4 fixture. Treat as a clean empty stream so the
		// caller (pkg/scheddgrpc) returns codes.OK + nil and the
		// gateway's consumer treats the early EOF as a normal
		// shutdown.
		<-ctx.Done()
		return nil
	}
	if sink == nil {
		return errors.New("sched: StreamWarmHints requires a non-nil sink")
	}
	ch, unsubscribe := e.warmBroadcaster.subscribe(defaultWarmHintBufCap)
	defer unsubscribe()
	for {
		select {
		case <-ctx.Done():
			return nil
		case at := <-heartbeat:
			// Empty IDs and a timestamp form a liveness heartbeat. It never
			// changes placement; Send stays serialized with normal events.
			if err := sink(WarmHintEvent{WrittenAt: at}); err != nil {
				return err
			}
		case ev, ok := <-ch:
			if !ok {
				// Broadcaster closed the channel (Engine shutdown).
				return nil
			}
			if err := sink(ev); err != nil {
				return err
			}
			// On the next loop iteration the select arms
			// <-ctx.Done() again, so a cancellation arriving
			// during sink(ev) is honoured at the top of the
			// next pass — no race against a missed event, and
			// no need for a duplicated ctx.Err() check here.
		}
	}
}

// WithValidatorArtifactCheck installs a shared artifact preflight for deployment
// priming. Ordinary wakes of an existing serving deployment do not depend on it.
func (e *Engine) WithValidatorArtifactCheck(check func(context.Context, string, string) error) *Engine {
	e.validatorArtifactCheck = check
	return e
}
