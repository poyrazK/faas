// Package sched holds schedd's policy core: the per-node admission ledger,
// the idle reaper, and eviction selection (spec §4.3). schedd is the single
// writer to the instances table and a single process, so this in-memory
// accounting needs no distributed locking — just a short-held mutex.
//
// Issue #97 / ADR-025 axis 3 re-states invariant §6.2-2 (Σ(ram+8) ≤
// 47,600 MB) per-node: each compute_node has its own admission_ceiling_mb
// (defaults to api.RAMAdmissionCeilingMB on the synthetic default-local
// row) and the ledger tracks reservations per node so the global ceiling
// is the sum of the per-node ceilings on a multi-node fleet. Single-box
// installs see identical behaviour because the default-local node
// carries the legacy 47,600 MB ceiling.
package sched

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// NodeLedger is schedd's per-node live RAM/vCPU/concurrency accounting.
// It is the mechanised form of invariants §6.2-1 (per-app concurrency,
// global — same app can't exceed max_concurrency regardless of how
// many nodes it lands on) and §6.2-2 (Σ(ram_mb + 8) ≤ admission ceiling,
// per-node — the legacy box-wide ceiling becomes the synthetic
// default-local node's ceiling; multi-node fleets get Σ over the
// per-node ceilings).
//
// schedd is single-leader CP and a single process, so a single mutex
// is sufficient — distributed locking is not needed. The per-app map
// stays global (concurrency is per-app, not per-node). The per-node
// map holds resident RAM + vCPU + entries, keyed by compute_node.id.
// The entries map preserves the legacy O(1) Release(instance) lookup
// because each reservation remembers its nodeID.
type NodeLedger struct {
	mu                sync.Mutex
	resident          map[string]*nodeReservation // node_id -> accounting (per-node ceiling check)
	perApp            map[string]int              // app_id -> instances counting toward concurrency (global, §6.2-1)
	perAppDeployment  map[string]int              // app_id|"\x00"|deployment_id -> per-deployment concurrency (ADR-072, issue #557 closure)
	perAppEnvironment map[string]int              // app_id|"\x00"|original environment -> serving concurrency (ADR-590)
	perAppProduction  map[string]int              // valid production ownership, including unpinned compatibility rows
	entries           map[string]*reservation     // instance_id -> reservation (cross-node lookup for Release)
	// byNode indexes entries by node and boosted holds the entries with a
	// CPU startup boost to expire (admission_index.go).
	byNode  map[string]map[string]*reservation
	boosted map[*reservation]struct{}
	// measured, when set, admits by measured memory (ADR-909): it returns a
	// node's measured charge and when it was taken. nil keeps invariant 2's
	// reservation check.
	measured MeasuredMemory
	// quietPaused, when set, lets the vCPU and CPU gates count only active
	// instances (ADR-1151, admission_cpu_discount.go).
	quietPaused QuietPaused
	// idleLadderFrozen, when set, leaves instances vmmd holds at the idle
	// ladder's freeze level out of measured admission's cap on reservations
	// (ADR-20261107122928, admission_idle_ladder.go).
	idleLadderFrozen IdleLadderFrozen
	// measuredCPU, when set, charges measured instances their measured CPU
	// at the vCPU and CPU gates (ADR 20261029151111, admission_cpu_discount.go).
	measuredCPU MeasuredCPU
	// cpuPressured, when set, reports whether a node is held under CPU
	// pressure (ADR 20261030100950): the gates then count its bookings in
	// full. The engine sets it from its node registry.
	cpuPressured func(nodeID string, now time.Time) bool
	// cpuAdmission counts what the vCPU and CPU gates would have refused
	// (ADR-20261109172421).
	cpuAdmission *cpuAdmission
	// agentMemory, when set with measured admission, charges agent run
	// VMs their measured memory (admission_agent_charge.go).
	agentMemory AgentMemory
	// sandboxMemory, when set with measured admission, charges sandbox
	// sessions their guest memory (ADR-20261205174347 §4).
	sandboxMemory AgentMemory
	now           func() time.Time // nil means time.Now; tests set it
}

func (l *NodeLedger) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// MeasuredMemory reports a node's measured memory charge (MB), the time the
// measurement reflects, and whether one is available and fresh.
type MeasuredMemory func(nodeID string) (mb int, asOf time.Time, ok bool)

// EnableMeasuredAdmission switches RAM admission to measured memory
// (ADR-909). Reservations may then reach MeasuredAdmissionMaxOvercommitPercent
// of a node's ceiling while the node's measured charge, plus every
// reservation admitted after that measurement and the request itself, stays
// under the ceiling. A node without a fresh measurement keeps the
// reservation check.
func (l *NodeLedger) EnableMeasuredAdmission(measured MeasuredMemory) {
	l.mu.Lock()
	l.measured = measured
	l.mu.Unlock()
}

type nodeReservation struct {
	residentRAM       int // Σ(ram_mb + PerVMOverheadMB) on this node
	usedVCPU          int // Σ guest-visible vCPU topology on this node
	usedCPUMillicores int // Σ sustained host CPU quota on this node
	ceilingMB         int // latest per-node RAM admission ceiling
	// frozenRAM is the part of residentRAM booked by frozen reservations
	// (ADR-1151). It stays outside measured admission's overcommit cap.
	frozenRAM int
	// agentDiscountMB is what agent runs booked below ram_mb + 8 under
	// measured charge: the reservation check adds it back.
	agentDiscountMB int
}

// reservation remembers the node it belongs to so Release can route
// the freed bytes back to the right per-node counter without a
// second lookup against the store. nodeID is empty for legacy
// single-box callers that pre-date PR #113; Release falls back to
// the box-wide counter in that case so the migration is non-breaking
// for tests that don't plumb node IDs.
type reservation struct {
	appID           string
	deploymentID    string // empty = legacy pre-#557 reservations (test seams); populated post-#557 via Admit's DeploymentID field
	environmentKey  string // authenticated original lifetime; empty = legacy production
	production      bool
	nodeID          string // empty = legacy box-wide accounting (test seams)
	admissionMB     int    // ram_mb + PerVMOverheadMB
	vcpu            int
	cpuMillicores   int
	deploymentScope string
	// cpuBoostMillicores is the temporary delta above the sustained quota.
	// It remains reserved until cpuBoostUntil (readiness + bounded tail).
	cpuBoostMillicores int
	cpuBoostUntil      time.Time
	countsConc         bool // still in {WAKING,COLD_BOOTING,RUNNING}
	admittedAt         time.Time
	// frozen marks a frozen reservation (ADR-1151): admissionMB is the
	// instance's measured charge and it books no vCPU, CPU or concurrency.
	frozen bool
	// frozenAt is when the reservation froze (or was seeded frozen), and
	// compressTried that proactive compression already asked vmmd about it
	// (ADR 20261031143521): compressing again frees little.
	frozenAt      time.Time
	compressTried bool
	// frozenSeeded marks a frozen reservation SeedLedger re-booked after a
	// restart at a stand-in charge; the first measurement replaces it
	// (SettleSeededFrozenCharge, ADR 20261031190030).
	frozenSeeded bool
	// agentRun marks an agent run VM (KindAgentRun). It has no instances
	// row, so no node measurement includes it. agentRAMMB and agentPeakMB
	// are its plan RAM and version peak, and agentDiscountMB is what it
	// booked below ram_mb + 8 (admission_agent_charge.go).
	agentRun                                 bool
	agentRAMMB, agentPeakMB, agentDiscountMB int
	// sandbox marks an agent run VM that is a sandbox session
	// (Request.Sandbox).
	sandbox bool
	// execution marks a code run VM (KindExecution). Like an agent run it has
	// no instances row, so no node measurement includes it.
	execution bool
}

// NewNodeLedger returns an empty per-node ledger. Backwards-compat
// alias kept under the old name so existing test files (which say
// NewLedger everywhere) compile unchanged — the rename is gradual.
func NewNodeLedger() *NodeLedger {
	return &NodeLedger{
		resident:          map[string]*nodeReservation{},
		perApp:            map[string]int{},
		perAppDeployment:  map[string]int{},
		perAppEnvironment: map[string]int{},
		perAppProduction:  map[string]int{},
		entries:           map[string]*reservation{},
		cpuAdmission:      newCPUAdmission(),
	}
}

// NewLedger is the legacy single-box constructor, preserved as an
// alias so PR #113's test sweep is the only place that updates the
// name. New code should call NewNodeLedger.
func NewLedger() *NodeLedger { return NewNodeLedger() }

// Kind discriminates the reservation shape so the ledger honours the
// right invariants per request class. The default zero value
// (KindWake) preserves byte-compatibility with pre-Tier-A5 callers —
// every existing Admit site that builds a literal Request struct gets
// KindWake and the per-app concurrency path runs unchanged.
type Kind uint8

// A flexible job may take spare capacity while leaving room for one ordinary
// app wake on every admitting node. The reserve is deliberately local so a
// busy node cannot consume another node's wake headroom.
const (
	flexibleAppReserveRAMMB         = 512 + api.PerVMOverheadMB
	flexibleAppReserveVCPU          = 1
	flexibleAppReserveCPUMillicores = api.DefaultAppCPUMillicores
)

const (
	// KindWake (default) is a standard wake-side reservation: counts
	// toward per-app concurrency (§6.2-1), per-node RAM (§6.2-2),
	// and per-node vCPU. Used by Wake / AdmitInstance.
	KindWake Kind = iota
	// KindMigration is a Tier A5 cross-node live-instance handoff
	// reservation: counts toward per-node RAM and vCPU (§6.2-2) but
	// NOT per-app concurrency (§6.2-1) — the migration target was
	// already counted in the source node's per-app concurrency, so
	// bumping here would double-count and artificially cap an app
	// that is mid-migration. Tier A5 (ADR-066) wires this into the
	// destination schedd at Phase 3 of the four-phase handoff.
	KindMigration
	// KindJob (issue #1184 Workstream A / ADR-099) is a run-to-
	// completion workload reservation: counts toward per-node RAM
	// (§6.2-2) and per-node vCPU, but NOT per-app concurrency
	// (§6.2-1) — jobs do not belong to an app. Per-account
	// concurrency is enforced separately via the
	// api.JobConcurrentPerAccount cap on the dispatch tick (M5),
	// which gates BEFORE the ledger Admit so the per-node ceiling
	// is only checked once the per-account pool has headroom.
	KindJob
	// KindSnapshotPrime is the deploy-time replacement reservation. It counts
	// toward per-node RAM/vCPU capacity, but not the app's serving
	// concurrency: a new revision must be primed while the old revision keeps
	// serving traffic.
	KindSnapshotPrime
	// KindWarmPool is a paused provisioned-capacity reservation. It counts
	// toward resident RAM/vCPU, but not serving concurrency until the
	// scheduler resumes it for a request.
	KindWarmPool
	// KindAppTask is a deployment-attached one-off command. It consumes real
	// node RAM/vCPU/CPU but is not a serving replica and therefore must not
	// consume the app's request-concurrency budget.
	KindAppTask
	// KindFrozen re-books a frozen instance (ADR-1151) when schedd seeds its
	// ledger after a restart: Request.FrozenChargeMB of RAM, no vCPU, CPU or
	// concurrency. A live freeze converts a reservation with Freeze instead.
	KindFrozen
	// A private rehearsal consumes node capacity independently of app replicas.
	KindDataRepairRehearsal
	// KindFork is a quarantined production fork (ADR-732). It holds real
	// node RAM/vCPU for its whole TTL but never serves traffic, so it must
	// not consume the app's request-concurrency budget (invariant 1) while
	// still counting toward the RAM ceiling (invariant 2).
	KindFork
	// KindAgentRun is one disposable agent run VM (ADR-20261027090010 §5, ADR-20261027090014 §2).
	// It counts toward per-node RAM, vCPU and CPU like a job and belongs to
	// no app; agentd enforces AgentRunConcurrentPerAccount before it asks.
	// It is admitted only on agent-pool nodes.
	KindAgentRun
	// KindExecution is one disposable code run VM (ADR-171 amendment 8). It
	// counts toward its node's RAM, vCPU and CPU and belongs to no app; apid
	// enforces ExecutionConcurrentPerAccount before the run is queued.
	KindExecution
)

// kindCountsConcurrency reports whether a reservation consumes the app's
// serving-concurrency budget. Snapshot priming is a deployment reservation
// that must overlap the old live revision; migration destinations and jobs
// have the same non-serving accounting semantics for different reasons.
func kindCountsConcurrency(kind Kind) bool {
	return kind != KindMigration && kind != KindJob && kind != KindSnapshotPrime && kind != KindWarmPool && kind != KindAppTask && kind != KindFrozen && kind != KindDataRepairRehearsal && kind != KindFork && kind != KindAgentRun && kind != KindExecution
}

// Request is an admission request for one instance (a wake or a build).
type Request struct {
	// ignoreCPUBudgets makes placement skip the vCPU and CPU budget gates:
	// observing cpu_admission, its retry after a refusal for CPU alone
	// (ADR-20261109172421).
	ignoreCPUBudgets bool
	Instance         string
	AppID            string
	// DeploymentID is the target deployment for the wake (ADR-072 /
	// issue #557 closure). The Engine resolves it from the wake
	// target before calling Admit — the gateway passes the latest
	// ready deployment id, the floor trigger passes the per-sweep
	// deployment id. Empty is the legacy single-box posture
	// (test seams + pre-#557 reservations); the per-deployment
	// concurrency counter is only incremented when this is non-empty.
	DeploymentID string
	// EnvironmentKey is derived by schedd from retained deployment ownership.
	// Guests and gateway scope hints cannot supply it. Empty retains legacy
	// production accounting; stages use their original environment UUID.
	EnvironmentKey string
	// ProductionEnvironment is derived from the retained deployment owner.
	// It bridges genuine unpinned production rows during rollout to pinned
	// production, without merging sibling stages or orphan reservations.
	ProductionEnvironment bool
	Plan                  api.Plan
	RAMMB                 int // the app's ram_mb (already validated ≤ plan cap)
	DeploymentScope       string
	// SidecarMBs (issue #463 / ADR-070 §Decision 6 / PR-C) is the
	// per-sidecar RAM slice sourced from the deployment's
	// `sidecars jsonb` column at Admit time. Each entry adds to the
	// billable shutter via `api.BillableRAMMBWithSidecars`; the cap
	// enforcement (SidecarCapMax = 5) happens upstream in apid's
	// Sidecar.Validate and the schema CHECK on migration 00118, so
	// the ledger trusts len(SidecarMBs) ≤ SidecarCapMax and never re-checks it.
	// Nil or empty = legacy no-sidecar shape; BillableRAMMB
	// (single-arg form) collapses to the same math in that case.
	SidecarMBs []int
	VCPU       int // guest-visible vCPUs for this instance
	// CPUMillicores is the sustained host CPU quota enforced by the
	// instance's parent cgroup. It is intentionally separate from VCPU:
	// guest topology may expose four vCPUs while cpu.max permits only one
	// physical core. Zero preserves legacy/test callers that pre-date host
	// CPU admission.
	CPUMillicores int
	// CPUStartupBoostMillicores is the temporary peak cgroup quota during
	// startup and its post-readiness tail. It is a total quota, not a delta;
	// values below CPUMillicores have no effect. CPUStartupBoostUntil bounds
	// the reservation and is durable so SeedLedger can reconstruct it.
	CPUStartupBoostMillicores int
	CPUStartupBoostUntil      time.Time
	// BookedCPUMillicores, when positive, is stamped on the admitted
	// instance's row as what it books once its startup boost ends, in place
	// of its app's configured CPU (ADR-20261101160231 step 5b). Only apps on
	// the guest_vcpu_from_cpu_apps list set it.
	BookedCPUMillicores int
	MaxConcurrency      int // the selected environment's deployed max (validated ≤ plan cap)
	// AllowConcurrencyOverlap permits exactly one counted serving instance
	// above the environment and shared plan ceilings. A candidate must overlap
	// a serving revision of that same environment; node RAM/vCPU limits and
	// the shared max+1 bound still apply.
	AllowConcurrencyOverlap bool
	// AllowConcurrencyRecovery accounts for already-resident startup rows even
	// when their deployed cap was lowered. It never authorizes a new VM; the
	// reconstructed counts prevent ordinary admits into an over-cap environment
	// or beyond the shared plan budget.
	AllowConcurrencyRecovery bool
	// Kind discriminates the reservation shape (see Kind doc). Zero
	// value (KindWake) is the standard wake path; KindMigration is
	// the Tier A5 destination-side reservation.
	Kind Kind
	// AgentPeakMB is a KindAgentRun's version p95 private peak
	// (ADR-20261027090015 §3); 0 means its version has no history yet.
	// Only measured charge (admission_agent_charge.go) reads it.
	AgentPeakMB int
	// Sandbox marks a KindAgentRun that is a sandbox session; only sandbox
	// measured charge (admission_agent_charge.go, ADR-20261205174347 §4)
	// reads it.
	Sandbox bool
	// FrozenChargeMB is the RAM a KindFrozen reservation books, at least
	// FrozenChargeFloorMB (ADR 20261031143521).
	FrozenChargeMB int
	// Flexible jobs may use only capacity above the per-node app wake
	// reserve. Placement applies the same reserve before selecting a node.
	Flexible bool
	// NodeID is the compute_node chosen by sched.ChoosePlacement at
	// the call site. The ledger does not pick placement — that's the
	// Engine's job. Empty NodeID means "legacy box-wide accounting"
	// (used by PR #113's pre-multi-node tests; production callers in
	// PR #113 always pass a non-empty value).
	NodeID string
	// PreferredNodeID is the sticky-warm affinity hint (placement
	// scheduler PR, ADR-025). The Engine populates this from
	// pkg/sched.WarmAffinity.LastWarmNode(AppID) before calling the
	// chooser; an empty value means "no hint, fall through to
	// least-loaded RAM headroom". The chooser honors this only when
	// the preferred node still has headroom — affinity is bias, never
	// a gate (ADR-005: cold boot must always work).
	PreferredNodeID string
	// PreferredNodeIDs is the set of compute nodes whose local cache has a
	// complete copy of the selected snapshot (issue #1054). It is a bias,
	// never a capacity gate: if every ready replica is full, placement falls
	// through to the normal fleet chooser and the shared backend remains the
	// cold-restore fallback.
	PreferredNodeIDs []string
	// ExcludeNodeIDs are nodes that already refused this wake before
	// starting its VM (ADR-20261022184531). The chooser skips them like
	// nodes without headroom; hints never bring them back.
	ExcludeNodeIDs []string
	// StaticEgressPinned restricts placement to StaticEgressNodeIDs: the
	// nodes the provider routes the app's pinned static egress address to
	// (ADR-20261128090000). Unlike the hints above it is a gate; an empty
	// list refuses every node, because no node can send from the address.
	StaticEgressPinned  bool
	StaticEgressNodeIDs []string
	// PendingLayerNodeID restricts placement to the node whose cache holds
	// the only copy of the deployment's app layer while its upload runs
	// (ADR-20261204195146). Empty means the shared store holds the layer.
	PendingLayerNodeID string
	// VolumeNodeIDs restricts placement to the nodes that have copies of the
	// volume versions the deployment reads (ADR-20261228093500 §3): a boot
	// elsewhere would wait for the download. Empty means no restriction.
	VolumeNodeIDs []string
	// PrioritizeSnapshotLocality is reserved for an authenticated deployment
	// smoke. The candidate's first public request must use a fitting node
	// already holding its snapshot when one is known; choosing an empty node
	// for extra CPU headroom can exhaust the smoke deadline on artifact pull.
	// Ordinary customer wakes retain CPU-first balancing. This never bypasses
	// RAM, vCPU, physical CPU, or node-lifecycle admission guards.
	PrioritizeSnapshotLocality bool
	// PreferredRegion (ADR-098 PR-D + amendment issue #954) is
	// the connection-aware placement bias, scoped to a single
	// deployment. The Engine populates this from
	// pkg/sched.UpstreamAffinity.Score(appID, deploymentScope)
	// before calling the
	// chooser; the chooser honors it via the upstream_fit
	// tie-break in betterCandidate. Empty value means "no
	// score, fall through to legacy tie-break" — the cache
	// cold path (no probe yet) MUST NOT bias the chooser. Like
	// PreferredNodeID, the region is bias, never a gate: a
	// preferred region with no headroom falls through to the
	// least-loaded path (ADR-005 cold-boot invariant).
	PreferredRegion string
	// SpreadReplicas places this instance away from the app's other live
	// instances: among the nodes that fit, those whose zone and then whose
	// own node hold the fewest of them (ADR-20261026140000). Service replicas
	// and minimum-instance floors set it. It is a preference among fitting
	// nodes, never a capacity gate: a fleet with one fitting node still admits.
	SpreadReplicas bool
	// AppInstancesByNode counts the app's live instances on each node for
	// SpreadReplicas. The Engine fills it from the ledger.
	AppInstancesByNode map[string]int
	// restorePressureAware marks snapshot restores whose placement may account
	// for other in-flight restore RPCs on each node. The Engine sets this only
	// for real snapshot restores; cold boots and deployment smokes keep their
	// existing placement rules.
	restorePressureAware bool
	// restoreSnapshot, when set, narrows placement to the nodes whose CPU can
	// restore this snapshot (ADR-20261024225612). Only snapshot restores set
	// it; cold boots may land on any node.
	restoreSnapshot *state.Snapshot
	// restorePressureByNode is a point-in-time count captured atomically with
	// restore placement reservation. It is a short-lived I/O-pressure hint, not
	// durable capacity accounting.
	restorePressureByNode map[string]int
	// NodeCeilingMB is the per-node RAM admission ceiling from
	// compute_nodes.admission_ceiling_mb for the chosen node. The
	// chooser already verified the request fits; the ledger uses this
	// instead of the legacy global api.RAMAdmissionCeilingMB so a
	// node with a smaller ceiling enforces that smaller cap. Zero or
	// negative falls back to api.RAMAdmissionCeilingMB (safe for
	// un-registered nodes and pre-multi-node test seams).
	NodeCeilingMB int
	// VCPUBudget is the per-node vCPU admission budget from
	// compute_nodes.vcpu_budget for the chosen node (Tier A2,
	// migration 00123). The chooser already verified the request
	// fits; the ledger uses this instead of the legacy box-wide
	// api.VCPUSlots so a node with a smaller budget enforces that
	// smaller cap. Zero or negative falls back to api.VCPUSlots
	// (safe for un-registered nodes and pre-multi-node test seams).
	VCPUBudget int
	// CPUBudgetMillicores is the physical host CPU admission ceiling for
	// the selected node. Placement derives it from compute_nodes.vpcpus at
	// 1000 millicores per host vCPU. Zero disables this newer guard only for
	// legacy/unregistered test seams; production placement always supplies
	// a positive value.
	CPUBudgetMillicores int
	// AllowResidentRecovery lets startup reconstruction account for VMs that
	// are already resident past a node's bare RAM, vCPU or physical CPU
	// budget: booked under measured admission's overcommit bound (ADR-909),
	// quiet-pause admission (ADR-1151), or before millicore admission was
	// enabled. SeedLedger runs before any node measurement exists, so without
	// it every row past the bare ceiling was dropped and its app's
	// concurrency undercounted (Hunt 18 H18-1). It never authorizes a new VM:
	// recovery records the full overcommitted total so every subsequent
	// normal admission remains blocked until the node falls back below its
	// budget.
	AllowResidentRecovery bool
	// ownerApp is the wake's app, read moments ago or held by the owner
	// cache under a generation the admission insert rechecks; placement's
	// ownership check uses it instead of reading the app again (ADR-1741).
	ownerApp *state.App
	// placementChargeMB, when positive, is the RAM the chooser fits in place
	// of ram_mb + 8, and placementHeadroomPercent the share of each node's
	// ceiling it leaves free: a sandbox session's terms under sandbox
	// measured charge (NodeLedger.SandboxPlacementTerms).
	placementChargeMB, placementHeadroomPercent int
	// agentPool restricts a KindAgentRun placement to these node IDs or names
	// (AgentRunner's configured pool).
	agentPool map[string]bool
	// basePool further restricts it to the nodes that stage a sandbox
	// session's platform base (ADR-20261128180407 amendment 2); nil: no
	// further restriction.
	basePool map[string]bool
	// captureNodeID further restricts it to the only node that holds the
	// capture the session restores, and only while that node is healthy and
	// within its CPU budgets; "": no further restriction.
	captureNodeID string
}

func (r Request) admissionMB() int {
	return api.BillableRAMMBWithSidecars(r.RAMMB, r.SidecarMBs)
}

// Admit reserves resources for one new instance, enforcing the
// per-node RAM headroom guard (spec §4.3 / invariant §6.2-2 re-stated
// per-node). It checks concurrency first (a per-app limit the
// customer can act on) then per-node capacity. On success it records
// the reservation; on failure it reserves nothing and returns an error
// exposing *api.Problem through errors.As.
//
// The single-box path keeps identical behaviour: when every
// reservation lives on the same node (the synthetic default-local),
// the per-node ceiling equals api.RAMAdmissionCeilingMB and the
// math collapses to the legacy single-counter form. The legacy
// "ledger.resident" field of pre-#97 code is gone — per-node
// counters carry the same invariant, just keyed.
func (l *NodeLedger) Admit(r Request) error {
	// Tier A5 / ADR-066: KindMigration skips LimitsFor. The
	// migration target's plan limits are already enforced on the
	// source node's Wake-time Admit; on the destination we only
	// need the per-node RAM + vCPU ceilings (invariant §6.2-2),
	// which use r.NodeCeilingMB / r.VCPUBudget directly. The
	// per-app concurrency check below is also skipped for
	// KindMigration, so Plan is unused on this path. Snapshot primes
	// still validate Plan because their RAM/vCPU shape is plan-derived;
	// they only bypass the serving-concurrency counter below.
	var limits api.Limits
	if r.Kind != KindMigration {
		l, ok := api.LimitsFor(r.Plan)
		if !ok {
			return fmt.Errorf("sched: admit: unknown plan %q", r.Plan)
		}
		limits = l
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expireCPUBoosts_locked(time.Now())
	l.ensureEnvironmentConcurrencyLocked()

	if _, dup := l.entries[r.Instance]; dup {
		return fmt.Errorf("sched: admit: instance %q already admitted", r.Instance)
	}
	if r.Kind == KindFrozen {
		l.admitFrozen_locked(r)
		return nil
	}

	// ADR-590: apply the deployed environment's configured cap and the shared
	// app plan budget together. Both counts are global across compute nodes.
	//
	// Tier A5 / ADR-066: KindMigration reservations SKIP this check.
	// The migration target was already counted in the source node's
	// per-app concurrency (the instance was RUNNING there before
	// Phase 1's Park). Counting it again on the destination would
	// artificially cap an app that's mid-migration — a customer with
	// 1 instance at MaxConcurrency=1 would see a transient ErrPlan
	// during the failover window even though no extra instance was
	// ever admitted. RAM/vCPU per-node ceilings (below) still apply.
	//
	// KindJob (issue #1184 / ADR-099) ALSO skips this check — jobs
	// have no appID. Per-account concurrency is enforced at the
	// dispatch tick (M5) via api.JobConcurrentPerAccount before the
	// ledger Admit is even called. RAM/vCPU per-node ceilings still
	// apply so a job fan-out can't blow the tenant budget.
	// KindSnapshotPrime skips the check because it is a replacement
	// reservation: the old revision remains live until the new
	// revision has been primed and its snapshot is ready.
	if kindCountsConcurrency(r.Kind) {
		capacity := l.servingCapacityLocked(r.AppID, r.EnvironmentKey, r.ProductionEnvironment, r.MaxConcurrency, limits, r.AllowConcurrencyOverlap)
		if limit, have, refused := capacity.refusal(); !r.AllowConcurrencyRecovery && refused {
			return explainAdmission(api.ErrPlanLimitConcurrencyAt(limits, limit, have),
				limitBlocker("concurrency_limit", "replicas", int64(have), int64(limit)))
		}
	}

	// Per-node RAM headroom (invariant §6.2-2 re-stated per-node).
	// The reservation is admitted iff the chosen node still has room
	// below its admission_ceiling_mb. The Engine reads the row
	// ceiling from compute_nodes and threads it into the Request;
	// r.NodeCeilingMB > 0 means a real row ceiling; ≤ 0 falls back
	// to the global api.RAMAdmissionCeilingMB (the legacy single-box
	// posture, and the safe default for un-registered nodes).
	ceiling := r.NodeCeilingMB
	if ceiling <= 0 {
		ceiling = l.ceilingForNode_locked(r.NodeID, limits)
	}
	node := l.resident[r.NodeID]
	if node == nil {
		node = &nodeReservation{ceilingMB: ceiling}
		l.resident[r.NodeID] = node
	} else if r.NodeCeilingMB > 0 {
		// Keep the aggregate headroom view aligned with the same row
		// ceiling used for this admission. Operators may tune a node's
		// ceiling while the process is running; the next admission then
		// refreshes the stored value for subsequent floor decisions.
		node.ceilingMB = ceiling
	}
	ramCeiling := ceiling
	if r.Kind == KindJob && r.Flexible {
		ramCeiling -= flexibleAppReserveRAMMB
	}
	if !r.AllowResidentRecovery {
		if err := l.ramHeadroom_locked(r, node, ramCeiling); err != nil {
			return err
		}
	}

	// Per-node vCPU and CPU budgets (Tier A2, migration 00123): CPU
	// decides where, never whether (ADR-20261109172421). Placement prefers
	// a node within them; here an admission past them is counted in
	// schedd_cpu_admission_would_refuse_total, not refused.
	if !r.AllowResidentRecovery {
		for _, over := range l.cpuOverBudget_locked(r, node) {
			l.cpuAdmission.refusedAt(over.gate)
		}
	}
	boostCPU := max(0, r.CPUStartupBoostMillicores-r.CPUMillicores)
	reservedCPU := r.CPUMillicores + boostCPU

	book, agentDiscount := l.agentBooking_locked(r)
	l.putEntry_locked(r.Instance, &reservation{
		appID: r.AppID, deploymentID: r.DeploymentID, environmentKey: r.EnvironmentKey, nodeID: r.NodeID,
		production:  r.ProductionEnvironment || r.EnvironmentKey == "",
		admissionMB: book, vcpu: r.VCPU, cpuMillicores: r.CPUMillicores,
		deploymentScope:    normalizedDeploymentScope(r.DeploymentScope),
		cpuBoostMillicores: boostCPU, cpuBoostUntil: r.CPUStartupBoostUntil,
		countsConc: kindCountsConcurrency(r.Kind),
		admittedAt: l.clock(),
		agentRun:   r.Kind == KindAgentRun, agentRAMMB: r.RAMMB, agentPeakMB: r.AgentPeakMB, agentDiscountMB: agentDiscount,
		sandbox:   r.Kind == KindAgentRun && r.Sandbox,
		execution: r.Kind == KindExecution,
	})
	node.residentRAM += book
	node.agentDiscountMB += agentDiscount
	node.usedVCPU += r.VCPU
	node.usedCPUMillicores += reservedCPU
	if kindCountsConcurrency(r.Kind) {
		l.perApp[r.AppID]++
		l.addEnvironmentConcurrencyLocked(l.entries[r.Instance])
		if r.DeploymentID != "" {
			l.perAppDeployment[r.AppID+"\x00"+r.DeploymentID]++
		}
	}
	return nil
}

// SetCPUStartupBoostUntil moves an admitted reservation's temporary CPU
// allowance to its actual expiry after vmmd returns from readiness. Until the
// call, the conservative provisional deadline supplied at Admit is retained.
func (l *NodeLedger) SetCPUStartupBoostUntil(instance string, until time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expireCPUBoosts_locked(time.Now())
	r := l.entries[instance]
	if r == nil || r.cpuBoostMillicores <= 0 {
		return false
	}
	if !until.After(time.Now()) {
		l.releaseCPUBoost_locked(r)
		return true
	}
	r.cpuBoostUntil = until
	return true
}

func (l *NodeLedger) expireCPUBoosts_locked(now time.Time) {
	for r := range l.boosted {
		if r.cpuBoostMillicores > 0 && !r.cpuBoostUntil.IsZero() && !now.Before(r.cpuBoostUntil) {
			l.releaseCPUBoost_locked(r)
		}
	}
}

func (l *NodeLedger) releaseCPUBoost_locked(r *reservation) {
	if r == nil || r.cpuBoostMillicores <= 0 {
		return
	}
	if node := l.resident[r.nodeID]; node != nil {
		node.usedCPUMillicores -= r.cpuBoostMillicores
		if node.usedCPUMillicores < 0 {
			node.usedCPUMillicores = 0
		}
	}
	r.cpuBoostMillicores = 0
	r.cpuBoostUntil = time.Time{}
	delete(l.boosted, r)
}

// ceilingForNode_locked resolves the per-node admission ceiling.
// Empty nodeID (legacy test seam) falls back to the global
// api.RAMAdmissionCeilingMB; the production path always passes a
// real NodeID plus a non-zero NodeCeilingMB on the Request (the
// Engine threads the row value from compute_nodes.admission_ceiling_mb
// at placement time). Per-row ceilings from migrations/00024 let
// operators tune a node's cap below the legacy 47,600 MB global
// without changing api.RAMAdmissionCeilingMB — the chooser already
// verified headroom at placement time, this is the load-bearing
// enforcement that survives a stale hint.
func (l *NodeLedger) ceilingForNode_locked(nodeID string, _ api.Limits) int {
	// Per-node ceiling enforcement lives on Request.NodeCeilingMB
	// (admission.go:107), populated by the chooser from
	// compute_nodes.admission_ceiling_mb at placement time. This
	// resolver is the safe fallback for callers that didn't thread
	// the row ceiling through the Request — i.e. un-registered
	// nodes, pre-multi-node test seams, and external callers that
	// build a Request with NodeCeilingMB=0. The global constant
	// is the floor in every case (CLAUDE.md invariant 2 — fleet
	// RAM admission ceiling 47,600 MB).
	return api.RAMAdmissionCeilingMB
}

// totalUsedVCPU_locked sums vCPU across all nodes. The fleet-wide
// sum is informational (the per-node gate is enforced inside Admit
// via Request.VCPUBudget); reaper/observability code reads it via
// the public UsedVCPU accessor. A multi-node fleet's fleet sum can
// grow past 160 — the per-node budget is the load-bearing check.
func (l *NodeLedger) totalUsedVCPU_locked() int {
	var n int
	for _, r := range l.resident {
		n += r.usedVCPU
	}
	return n
}

// BeginSnapshot drops an instance's concurrency contribution while keeping its
// RAM/vCPU reservation (it is still resident during SNAPSHOTTING, §6.2-2 but not
// §6.2-1). Idempotent.
func (l *NodeLedger) BeginSnapshot(instance string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureEnvironmentConcurrencyLocked()
	e := l.entries[instance]
	if e != nil && e.countsConc {
		e.countsConc = false
		l.perApp[e.appID]--
		l.cleanupApp(e.appID)
		l.releaseEnvironmentConcurrencyLocked(e)
		if e.deploymentID != "" {
			key := e.appID + "\x00" + e.deploymentID
			l.perAppDeployment[key]--
			if l.perAppDeployment[key] <= 0 {
				delete(l.perAppDeployment, key)
			}
		}
	}
}

// PromoteWarm converts a paused warm-pool reservation into a serving
// reservation. The resident RAM/vCPU reservation is unchanged; only the
// per-app concurrency counters are restored. The caller performs the normal
// max-concurrency gate while holding the app lock before resuming the VM.
// Unknown or already-serving entries are harmless and return false.
func (l *NodeLedger) PromoteWarm(instance string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureEnvironmentConcurrencyLocked()
	e := l.entries[instance]
	if e == nil || e.countsConc {
		return false
	}
	e.countsConc = true
	l.perApp[e.appID]++
	l.addEnvironmentConcurrencyLocked(e)
	if e.deploymentID != "" {
		l.perAppDeployment[e.appID+"\x00"+e.deploymentID]++
	}
	return true
}

// Release frees an instance's entire reservation when it parks/stops (§6.2-4).
// Unknown instances are ignored. The reservation remembers its nodeID, so
// the per-node resident counter is decremented without a second lookup
// against the store.
// ResidentFor returns true if the ledger holds a slot for the
// given instance (Task #62 source-ledger release backstop).
// Read-only — does not mutate state. Used by the recovery
// reconciler (Engine.ReconcileDeadNodeInstances) after a
// conditional UPDATE returns ErrConflict: when the peer has
// already moved the row but the ledger slot wasn't freed by
// the peer's path (the single-point-of-failure race the
// gateway-listener used to leave open), this returns true so
// the caller can call Release as a backstop.
//
// Safe on a nil receiver — returns false (no slot held).
func (l *NodeLedger) ResidentFor(instance string) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.entries[instance]
	return ok
}

func (l *NodeLedger) Release(instance string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureEnvironmentConcurrencyLocked()
	e := l.entries[instance]
	if e == nil {
		return
	}
	l.dropEntry_locked(instance)
	if node, ok := l.resident[e.nodeID]; ok {
		node.residentRAM -= e.admissionMB
		if node.residentRAM < 0 {
			node.residentRAM = 0
		}
		if e.frozen {
			node.frozenRAM = max(node.frozenRAM-e.admissionMB, 0)
		}
		node.agentDiscountMB = max(node.agentDiscountMB-e.agentDiscountMB, 0)
		node.usedVCPU -= e.vcpu
		if node.usedVCPU < 0 {
			node.usedVCPU = 0
		}
		node.usedCPUMillicores -= e.cpuMillicores + e.cpuBoostMillicores
		if node.usedCPUMillicores < 0 {
			node.usedCPUMillicores = 0
		}
		if node.residentRAM == 0 && node.usedVCPU == 0 && node.usedCPUMillicores == 0 {
			delete(l.resident, e.nodeID)
		}
	}
	if e.countsConc {
		l.perApp[e.appID]--
		l.cleanupApp(e.appID)
		l.releaseEnvironmentConcurrencyLocked(e)
		if e.deploymentID != "" {
			key := e.appID + "\x00" + e.deploymentID
			l.perAppDeployment[key]--
			if l.perAppDeployment[key] <= 0 {
				delete(l.perAppDeployment, key)
			}
		}
	}
}

func (l *NodeLedger) cleanupApp(appID string) {
	if l.perApp[appID] <= 0 {
		delete(l.perApp, appID)
	}
}

// ResidentRAM returns the global Σ(ram+8) in MB across every node.
// Used by the reaper's headroom gate (loop.go); the per-node
// ceiling is enforced inside Admit, but the reaper works on the
// global instance set so the global sum is what it needs.
func (l *NodeLedger) ResidentRAM() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	var n int
	for _, r := range l.resident {
		n += r.residentRAM
	}
	return n
}

// ResidentRAMForNode returns the Σ(ram+8) on a single node. The
// per-node ceiling check inside Admit uses an internal lookup;
// this is the public read used by tests / future telemetry.
func (l *NodeLedger) ResidentRAMForNode(nodeID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.resident[nodeID]; ok {
		return r.residentRAM
	}
	return 0
}

// UsedVCPUForNode returns the Σ(vcpu) on a single node. The
// per-node budget check inside Admit uses an internal lookup;
// this is the public read used by the placement chooser
// (Engine.choosePlacementLocked) to thread the per-node vCPU
// used state into the request. Tier A2.
func (l *NodeLedger) UsedVCPUForNode(nodeID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.resident[nodeID]; ok {
		return r.usedVCPU
	}
	return 0
}

// UsedCPUMillicoresForNode returns the summed sustained cgroup CPU quota on a
// single node. Placement uses this physical-capacity view independently from
// UsedVCPUForNode, which remains the guest-topology budget.
func (l *NodeLedger) UsedCPUMillicoresForNode(nodeID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.expireCPUBoosts_locked(time.Now())
	if r, ok := l.resident[nodeID]; ok {
		return r.usedCPUMillicores
	}
	return 0
}

// HeadroomMB returns the global MB remaining across every active
// node. The per-node ceiling is enforced inside Admit; this is the
// reaper's view of the fleet-wide headroom.
func (l *NodeLedger) HeadroomMB() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Global headroom is sum(per-node ceiling - resident) across nodes;
	// collapsing to api.RAMAdmissionCeilingMB for the legacy empty-node
	// case keeps backwards compatibility for tests that pre-date PR #113.
	if len(l.resident) == 0 {
		return api.RAMAdmissionCeilingMB
	}
	var head int
	for nodeID, r := range l.resident {
		ceiling := r.ceilingMB
		if ceiling <= 0 {
			ceiling = l.ceilingForNode_locked(nodeID, api.Limits{})
		}
		head += ceiling - r.residentRAM
	}
	if head < 0 {
		head = 0
	}
	return head
}

// AdmissionHeadroomMB is the most RAM one more reservation can take on a
// single node under the rule Admit applies: the largest
// ceiling - AdmissionUsedMB over the nodes the ledger knows, or the global
// ceiling when it knows none. Unlike HeadroomMB it does not sum the nodes:
// under measured admission (ADR-909) a node's reservations may pass its bare
// ceiling, and that negative term made every floor report ram_ceiling while
// Admit would have placed it.
func (l *NodeLedger) AdmissionHeadroomMB() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.resident) == 0 {
		return api.RAMAdmissionCeilingMB
	}
	best := 0
	for nodeID, r := range l.resident {
		ceiling := r.ceilingMB
		if ceiling <= 0 {
			ceiling = l.ceilingForNode_locked(nodeID, api.Limits{})
		}
		used, _ := l.admissionMemory_locked(nodeID, r, ceiling).used()
		best = max(best, ceiling-used)
	}
	return best
}

// Concurrency returns the number of instances of appID counting toward its cap.
func (l *NodeLedger) Concurrency(appID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.perApp[appID]
}

// InstancesForApp returns the instances this ledger holds a reservation for
// under appID, whatever their state (ADR 20261103131546).
// AppsWithReservations returns the apps this ledger holds any reservation
// for, sorted, for the reservation audit.
func (l *NodeLedger) AppsWithReservations() []string {
	l.mu.Lock()
	seen := make(map[string]bool)
	for _, r := range l.entries {
		if r.appID != "" {
			seen[r.appID] = true
		}
	}
	l.mu.Unlock()
	apps := make([]string, 0, len(seen))
	for id := range seen {
		apps = append(apps, id)
	}
	sort.Strings(apps)
	return apps
}

func (l *NodeLedger) InstancesForApp(appID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var ids []string
	for id, r := range l.entries {
		if r.appID == appID {
			ids = append(ids, id)
		}
	}
	return ids
}

// AppPlacements returns each app and node pair this ledger holds a
// reservation for, whatever its state: a frozen or warm instance keeps the
// app's secrets reachable on its node too.
func (l *NodeLedger) AppPlacements() []AppPlacement {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	seen := make(map[AppPlacement]bool)
	for _, r := range l.entries {
		if r.appID != "" && r.nodeID != "" {
			seen[AppPlacement{AppID: r.appID, NodeID: r.nodeID}] = true
		}
	}
	l.mu.Unlock()
	out := make([]AppPlacement, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	return out
}

// AppInstancesByNode counts appID's serving reservations on each node, the
// instances replica spread keeps apart (ADR-20261026140000). The owner
// scheduler admits every instance of its apps, so its ledger sees them all.
func (l *NodeLedger) AppInstancesByNode(appID string) map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	byNode := make(map[string]int)
	for _, r := range l.entries {
		if r.appID == appID && r.countsConc {
			byNode[r.nodeID]++
		}
	}
	return byNode
}

// ConcurrencyForDeployment returns the per-(app, deployment) live
// instance count that the ledger tracks (ADR-072, issue #557 closure).
// The floor trigger reads this for per-deployment floor arithmetic;
// the reaper reads the same path. Returns 0 when no instance of the
// (app, deployment) pair is currently admitted (or the deployment
// id was empty on the Admit request — the legacy test seam).
//
// Per-deployment counter keys are `appID + "\x00" + deploymentID`.
// The "\x00" separator is invalid in both Postgres UUIDs and our
// internal id namespace, so a key collision is impossible.
func (l *NodeLedger) ConcurrencyForDeployment(appID, deploymentID string) int {
	if appID == "" || deploymentID == "" {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.perAppDeployment[appID+"\x00"+deploymentID]
}

// HasOtherRevisionInScope checks only counted reservations, so snapshot primes,
// parked rows, and migration destination memory cannot authorize an overlap.
func (l *NodeLedger) HasOtherRevisionInScope(appID, deploymentID, scope string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	scope = normalizedDeploymentScope(scope)
	for _, entry := range l.entries {
		if entry.countsConc && entry.appID == appID && entry.deploymentID != "" &&
			entry.deploymentID != deploymentID && entry.deploymentScope == scope {
			return true
		}
	}
	return false
}

// UsedVCPU returns reserved vCPU slots (global sum across nodes).
func (l *NodeLedger) UsedVCPU() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.totalUsedVCPU_locked()
}

// NodeCount returns the number of distinct compute_nodes currently
// holding reservations. Used by tests to assert the per-node
// accounting is split as expected. Production code uses the Store
// for the authoritative node list.
func (l *NodeLedger) NodeCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.resident)
}

// ramHeadroom_locked is invariant 2's RAM check, or ADR-909's measured
// variant when measured admission is enabled.
func (l *NodeLedger) ramHeadroom_locked(r Request, node *nodeReservation, ramCeiling int) error {
	memory := l.admissionMemory_locked(r.NodeID, node, ramCeiling)
	if memory.fresh && r.Kind == KindAgentRun && l.measuredChargeFor_locked(r.Sandbox) {
		return l.agentRAMHeadroom_locked(r, memory)
	}
	want := r.admissionMB()
	used, basis := memory.used()
	if used+want > ramCeiling {
		return explainAdmission(api.ErrCapacity(fmt.Sprintf(
			"RAM headroom: node %q %s %d MB + %d MB requested exceeds the %d MB per-node admission ceiling",
			r.NodeID, basis, used, want, ramCeiling)), resourceBlocker("node_ram", "ram_mb", int64(want)))
	}
	return nil
}

// Apps, agent runs and sandboxes share the same two node totals. A run's
// charge and booking can differ, so keep these separate until admission.
type admissionMemory struct {
	ceiling, measured, reserved int
	fresh                       bool
}

func (l *NodeLedger) admissionMemory_locked(nodeID string, node *nodeReservation, ceiling int) admissionMemory {
	if l.measured != nil {
		if measured, ok := l.measuredUsed_locked(nodeID); ok {
			// Frozen and L2 app reservations leave only the overcommit cap.
			// Their measured memory still counts against the ceiling.
			reserved := node.residentRAM - node.frozenRAM - l.idleLadderDiscountMB_locked(nodeID, ceiling)
			return admissionMemory{ceiling: ceiling, measured: measured, reserved: reserved, fresh: true}
		}
	}
	// Without fresh measurements every VM counts at its full reservation.
	return admissionMemory{ceiling: ceiling, reserved: node.residentRAM + node.agentDiscountMB}
}

// used gives the binding figure for a request whose charge equals its booking.
func (m admissionMemory) used() (int, string) {
	if !m.fresh {
		return m.reserved, basisResident
	}
	// reserved + request <= cap  <=>  reserved - (cap - ceiling) + request <= ceiling
	if capped := m.reserved - (m.reservationCap() - m.ceiling); capped > m.measured {
		return capped, "reservations beyond the overcommit allowance"
	}
	return m.measured, "measured"
}

func (m admissionMemory) reservationCap() int {
	return m.ceiling * api.MeasuredAdmissionMaxOvercommitPercent / 100
}

// basisResident names the reservation figure in capacity errors.
const basisResident = "resident"

// measuredUsed_locked is the node's measured charge plus what no
// measurement includes: every reservation admitted after it, and agent run
// VMs at all, since the measurement sums instances rows and agent runs have
// none. ok is false without a fresh measurement.
func (l *NodeLedger) measuredUsed_locked(nodeID string) (int, bool) {
	used, asOf, ok := l.measured(nodeID)
	if !ok {
		return 0, false
	}
	// The measurement cannot include instances admitted after it, nor agent
	// run or code run VMs at all: it sums instances rows, and they have none.
	agents := l.agentSamples_locked(nodeID)
	for id, e := range l.entriesOnNode_locked(nodeID) {
		switch {
		case e.agentRun:
			used += agents.charge(id, e)
		case e.execution:
			used += e.admissionMB
		case e.admittedAt.After(asOf):
			used += e.admissionMB
		}
	}
	return used, true
}

// AdmissionUsedMB is the RAM a node counts against its admission ceiling
// for the next reservation: ResidentRAMForNode by default, the measured
// figure under measured admission (ADR-909). The placement chooser uses it
// as the ledger floor so it agrees with Admit.
func (l *NodeLedger) AdmissionUsedMB(nodeID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	node := l.resident[nodeID]
	if node == nil {
		node = &nodeReservation{}
	}
	ceiling := node.ceilingMB
	if ceiling <= 0 {
		ceiling = l.ceilingForNode_locked(nodeID, api.Limits{})
	}
	used, _ := l.admissionMemory_locked(nodeID, node, ceiling).used()
	return used
}

// MeasuredAsOf is when the measurement measured admission uses for nodeID
// was taken; ok is false without measured admission or a fresh measurement.
func (l *NodeLedger) MeasuredAsOf(nodeID string) (asOf time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.measured == nil {
		return time.Time{}, false
	}
	_, asOf, ok = l.measured(nodeID)
	return asOf, ok
}

// MeasuredAdmissionEnabled reports whether EnableMeasuredAdmission is on.
func (l *NodeLedger) MeasuredAdmissionEnabled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.measured != nil
}

// ReservationPercent is how far Σ(ram_mb + 8) on nodeID may reach, as a
// percent of its admission ceiling, for an admission this ledger makes now:
// the ADR-909 overcommit bound while a fresh measurement of the node drives
// admission, otherwise 100. The durable per-node guard enforces it (ADR-909
// amendment 1), so a measured admission is not refused at the bare ceiling.
func (l *NodeLedger) ReservationPercent(nodeID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.measured == nil {
		return 100
	}
	if _, _, ok := l.measured(nodeID); !ok {
		return 100
	}
	return api.MeasuredAdmissionMaxOvercommitPercent
}

// CeilingForNode is the RAM admission ceiling the ledger last applied on a
// node, or the global ceiling for a node it has not admitted to.
func (l *NodeLedger) CeilingForNode(nodeID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if node := l.resident[nodeID]; node != nil && node.ceilingMB > 0 {
		return node.ceilingMB
	}
	return l.ceilingForNode_locked(nodeID, api.Limits{})
}

// cpuOverBudget is a per-node budget an admission would pass: its
// schedd_cpu_admission_would_refuse_total gate, and the refusal it made
// before memory became the only capacity limit (ADR-20261109172421).
type cpuOverBudget struct {
	gate string
	err  error
}

// cpuOverBudget_locked lists the per-node vCPU and CPU budgets r would pass
// on node, with the discounts placement applies. r.VCPUBudget > 0 is the
// row's compute_nodes.vcpu_budget; ≤ 0 falls back to api.VCPUSlots. Host
// CPU is measured apart from guest-visible vCPU topology: the CPU booking,
// with any temporary startup boost, against the node's physical CPU.
func (l *NodeLedger) cpuOverBudget_locked(r Request, node *nodeReservation) []cpuOverBudget {
	vcpuCeiling := r.VCPUBudget
	if vcpuCeiling <= 0 {
		vcpuCeiling = api.VCPUSlots
	}
	if r.Kind == KindJob && r.Flexible {
		vcpuCeiling -= flexibleAppReserveVCPU
	}
	discountVCPU, discountCPU := l.cpuDiscount_locked(r.NodeID)
	overcommitCap := l.overcommitCap_locked()
	pressure := ""
	if l.nodeCPUPressured_locked(r.NodeID) {
		pressure = " (node under CPU pressure: every booking counts)"
	}
	var over []cpuOverBudget
	if vcpuUsed := quietEffective(node.usedVCPU, discountVCPU, vcpuCeiling, overcommitCap); vcpuUsed+r.VCPU > vcpuCeiling {
		over = append(over, cpuOverBudget{gate: CPUGateLedgerVCPU, err: explainAdmission(api.ErrCapacity(fmt.Sprintf(
			"vCPU headroom: node %q busy %d + %d requested exceeds the %d per-node vCPU budget%s",
			r.NodeID, vcpuUsed, r.VCPU, vcpuCeiling, pressure)), resourceBlocker("node_vcpu", "vcpu", int64(r.VCPU)))})
	}
	reservedCPU := r.CPUMillicores + max(0, r.CPUStartupBoostMillicores-r.CPUMillicores)
	cpuCeiling := r.CPUBudgetMillicores
	if r.Kind == KindJob && r.Flexible && cpuCeiling > 0 {
		cpuCeiling -= flexibleAppReserveCPUMillicores
	}
	cpuUsed := quietEffective(node.usedCPUMillicores, discountCPU, cpuCeiling, overcommitCap)
	if reservedCPU > 0 && r.CPUBudgetMillicores > 0 && cpuUsed+reservedCPU > cpuCeiling {
		over = append(over, cpuOverBudget{gate: CPUGateLedgerCPU, err: explainAdmission(api.ErrCapacity(fmt.Sprintf(
			"CPU headroom: node %q reserved %d millicores + %d requested (including temporary startup boost) exceeds the %d millicore physical CPU budget%s",
			r.NodeID, cpuUsed, reservedCPU, cpuCeiling, pressure)), resourceBlocker("node_cpu", "cpu_millicores", int64(reservedCPU)))})
	}
	return over
}
