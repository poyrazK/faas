// Package sched — daemon glue that translates pg_notify events into ledger
// updates and instance state writes. schedd is the sole writer to the
// instances table (spec §Component ownership); this file owns the loop that
// reacts to apid's notifications and drives the reaper tick. All instance
// mutation (create, transition, snapshot, destroy) goes through the Engine —
// the Loop is pure glue that decides *when* to act, not *how*.
package sched

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"go.opentelemetry.io/otel/attribute"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/audit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/dependencytrace"
	"github.com/onebox-faas/faas/pkg/exclusivework"
	"github.com/onebox-faas/faas/pkg/httpjson"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/sched/floor"
	"github.com/onebox-faas/faas/pkg/sched/flowcount"
	"github.com/onebox-faas/faas/pkg/sched/prewarm"
	"github.com/onebox-faas/faas/pkg/sched/recentload"
	"github.com/onebox-faas/faas/pkg/sched/scaleup"
	"github.com/onebox-faas/faas/pkg/sched/targets"
	"github.com/onebox-faas/faas/pkg/state"
	pkgtrace "github.com/onebox-faas/faas/pkg/trace"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// invocationFailureDetailMaxBytes bounds the failure detail copied from a
// failed invocation's body into the invocation record. The body is
// application output, so it is truncated with safetext.Ellipsis: the cut
// lands on a rune boundary and the ellipsis is charged to the budget rather
// than pushing the result three bytes past it.
const invocationFailureDetailMaxBytes = 512

// reaperParkTimeout bounds the synchronous Engine.Park call made by the
// scheduler loop. Firecracker snapshot creation is normally fast, but a
// saturated disk can take considerably longer; without a bound, one stalled
// park blocks the loop and prevents the state watchdog from reclaiming the
// row. Deployment priming is intentionally separate and keeps its existing
// build/snapshot budget.
const reaperParkTimeout = 2 * time.Minute

// gatewayInvocationResponseMaxBytes bounds the JSON envelope returned by the
// internal gateway. Invocation results are customer-controlled, so the
// scheduler must not decode an unbounded upstream body into memory.
const gatewayInvocationResponseMaxBytes = 1 << 20

// lifecycleReconcileMaxPerTick bounds the durable deletion sweep. Deletion
// cleanup is retryable and oldest-first at the store layer, so a bounded pass
// gives every schedd tick a predictable cost without allowing one abandoned
// account or app to monopolise the scheduler.
const lifecycleReconcileMaxPerTick = 100

// Loop subscribes to the pg_notify channels schedd cares about and reacts. It
// runs the idle reaper on a 10 s tick and cron on a 60 s tick (spec §4.3). The
// Engine holds the store, ledger, and vmmd client; the Loop only orchestrates.
type Loop struct {
	pool    *pgxpool.Pool
	engine  *Engine
	log     *slog.Logger
	gateway GatewaySynth
	// Issue #757 / ADR-0NN (commit #14): the trigger dispatch tick
	// posts batch envelopes to the gateway's batch endpoint.
	// gatewayHTTPClient + gatewayBaseURL carry the http.Client +
	// base URL so dispatch_triggers.go doesn't have to reach
	// through the GatewaySynth interface.
	gatewayHTTPClient *http.Client
	gatewayBaseURL    string
	// triggerClaimRenewInterval is how often a running trigger batch renews
	// its record claims; zero means api.TriggerRecordClaimRenewInterval.
	// Tests shorten it.
	triggerClaimRenewInterval time.Duration
	// triggerPollers caches one triggerSource per trigger id.
	// triggerPollerConfigs holds the fingerprint of the config each
	// poller was built from: a changed trigger (credentials, topic, URL)
	// gets a new poller, and a trigger no longer enabled has its poller
	// closed on the next tick.
	triggerPollersMu     sync.Mutex
	triggerPollers       map[string]triggerSource
	triggerPollerConfigs map[string]string
	// triggerRescues is when each trigger last looked for overdue records.
	triggerRescues map[string]time.Time
	// queuePushLanes holds each push-queue trigger's lane allowance
	// (ADR-972). In memory and per schedd; a restart ramps from one lane.
	queuePushLanes queuePushLaneAllowance
	// queueHoldRefreshed is when each held push-queue trigger last refreshed
	// its messages' retention (trigger ID → time.Time; ADR-20261113180000).
	queueHoldRefreshed sync.Map
	// brokerLanes tracks broker trigger lanes and app owners (ADR-20261027162741).
	brokerLanes brokerLanes
	// triggerSecretIdentities opens Kafka credentials only in the
	// short-lived trigger copy passed to a poller factory: the delivery
	// seal-domain identity first, then the fleet and host identities
	// (current and previous during a rotation).
	triggerSecretIdentities []*agekey.Identity
	// triggerConfigOpener, when set, opens a broker trigger's credentials
	// by reference through the control plane's secretd instead of
	// triggerSecretIdentities (ADR-20261110210000 slice 3g).
	triggerConfigOpener TriggerConfigOpener
	// recordRate caps the records each app's broker triggers take per
	// second (ADR-20261101093015); nil leaves broker polls uncapped.
	recordRate *TriggerRecordRateLimiter
	// triggerWakeup is the channel-side wakeup signal the schedd's
	// pg_notify subscriber delivers on every NotifyTriggerReady +
	// NotifyTriggerChanged payload (commit #16). The Loop's run
	// selects on it alongside the 1s ticker so an idle broker
	// doesn't sit for a full 1s tick before the first batch.
	triggerWakeup     chan struct{}
	triggerWakeupOnce sync.Once
	// work is the bounded off-loop task pool (ADR-191). It owns every
	// handler arm that must not run on the select goroutine: the
	// snapshot_prime VM work that used to have its own slot pool, plus
	// the four reconcile arms that used to escape with an unbounded
	// `go func`, plus slow workflow, trigger, and event dispatch ticks.
	// Lazily built by workPool() so a Loop constructed
	// without Run (tests) still dispatches.
	work                        *workPool
	workOnce                    sync.Once
	eventFanoutLastPrune        time.Time
	eventFanoutBacklog          bool
	eventBackfillLifecycleAt    time.Time
	eventClaimRenewalEvery      time.Duration
	eventFanoutHistoryLastPrune time.Time
	eventRecipientClaims        bool
	// eventRoutingHealthAt is the last routing health read; the fanout sweep
	// runs on one work-pool slot, so it needs no lock.
	eventRoutingHealthAt time.Time
	// eventRoutingPaused remembers the events kill switch state for its log.
	eventRoutingPaused bool
	now                func() time.Time
	flowCounts         FlowCounter
	// inboundFlowsOnly, when it reports true, makes G7 count only the open
	// flows a peer opened toward an instance (runtime config
	// idle_inbound_flows_only_enabled). Nil keeps every open flow.
	inboundFlowsOnly      func() bool
	flowReaderUnavailable sync.Once
	ops                   *wire.OpsMetrics // issue #171 shared registry; nil safe
	// ownedApps is the previous reaper tick's owned app set, for
	// forgetDepartedApps (ADR 20261103131546).
	ownedAppsMu  sync.Mutex
	ownedApps    map[string]struct{}
	primeMetrics *snapshotPrimeMetrics
	// primeRecoveryOffset is owned by the coalesced fleet recovery work item.
	// It lets bounded sweeps progress beyond persistent older blocked rows.
	primeRecoveryOffset int
	cronMetrics         *commandCronMetrics
	// cronResume asks the main loop to continue a cron sweep that used its
	// slice; cronSweepTried holds the crons the minute's sweep already
	// dispatched (runCronSweep) and cronSweepMinute the minute it belongs to.
	cronResume            chan struct{}
	cronSweepTried        map[string]struct{}
	cronSweepMinute       time.Time
	cronSweepSlice        time.Duration
	audit                 *audit.Auditor                          // cron-fired audit row writer; nil opts out (no row written)
	watchdog              *Watchdog                               // §6.1 watchdog; nil means "no watchdog" (tests can opt out)
	liveness              *wire.Liveness                          // ADR-190 main-loop progress beats; nil opts out
	retention             *Retention                              // §17 retention sweep; nil means "no retention" (tests can opt out)
	deadLetterRetention   *DeadLetterRetention                    // unified Failed Events projection retention
	invocationsRetention  *InvocationsRetention                   // ADR-134 PR-B: invocations retention + deadline-breach sweep; nil opts out
	triggersRetention     *TriggersRetention                      // ADR-134 PR-E: trigger_records retention sweep; nil opts out
	heartbeat             *Heartbeat                              // issue #97 / ADR-025 axis 3 (PR #114) per-node liveness; nil opts out
	diskDrift             *DiskDrift                              // PR scale-out readiness #3 read-only /srv/fc/snap vs DB drift sweep; nil opts out
	migratingWatchdog     *MigratingWatchdog                      // Tier A6 / ADR-067 wedged-migration self-healer; nil opts out
	deadNodeReconciler    *DeadNodeReconciler                     // dead-node billing-leak self-healer; nil opts out (no ticker arm)
	instanceDivergence    *DeadNodeReconciler                     // ADR-191 vmmd-vs-row divergence sweep; nil opts out (no ticker arm)
	adoptionReports       *DeadNodeReconciler                     // vmmd restart adoption reports (adoption ADR §3); nil opts out
	instStats             InstanceStatsPoller                     // issue #170 / PR-A per-{app,node} metrics poller; nil opts out
	instanceActivity      InstanceActivityReader                  // fresh per-instance request activity used by scale-in; nil opts out
	idleLadderMetrics     *IdleLadderIdleOutMetrics               // ADR-20261107122928 idle-out series; nil records nothing
	scaleup               *scaleup.Trigger                        // issue #169 / #172 reactive scale-up trigger; nil opts out
	scaleupMu             sync.Mutex                              // serializes asynchronous scale-up ticks
	scaleupRunning        bool                                    // true while one scale-up tick is in flight
	targets               *targets.Trigger                        // issue #462 (PR-C) concurrent_requests target trigger; nil opts out
	floor                 *floor.Trigger                          // issue #557 / ADR-071 proactive min-instances floor reconciler; nil opts out
	prewarm               *prewarm.Trigger                        // scheduled/predicted demand-window capacity restore; nil opts out
	cronPrewake           *cronPrewake                            // ADR-20261107122928 amendment 3: prewarm intents before HTTP cron fires; nil opts out
	spare                 spareInstances                          // ADR-20261225153000 spare_instances demand windows; empty until an app sets it
	recentLoad            *recentload.RecentLoad                  // issue #171 aggressive-reaper signal mirror; nil opts out
	fleetRates            fleetRequestRates                       // H4-70 fleet-wide demand from instances.request_count
	livenessWindow        *LivenessWindow                         // issue #554 / ADR-078 per-deployment liveness-restart tracker; nil opts out (Engine does not call ParkDeployment)
	appDelete             *AppDeleteSubscriber                    // ADR-098 app_delete handler; nil = no-op dispatch (tests / opt-out)
	privateNetwork        *PrivateNetworkAttachmentSubscriber     // durable private-route detach handler; nil = no-op dispatch
	privateNetworkPolicy  *PrivateNetworkPolicySubscriber         // durable network policy convergence handler; nil = no-op dispatch
	privateNetworkPeering *PrivateNetworkPeeringSubscriber        // durable peering withdrawal/replay handler; nil = no-op dispatch
	privateNetworkDelete  *PrivateNetworkFabricDeletionSubscriber // durable node-fabric teardown handler; nil = no-op dispatch
	reaperAggressive      bool                                    // issue #171 FAAS_REAPER_AGGRESSIVE; default ON; false = skip the new path
	reaperParkCap         int                                     // issue #171 per-app per-tick park cap; default MaxParksPerTickPerApp
	// lastFloorByApp (issue #557 closure / ADR-072): per-app
	// effective floor from the previous reaper tick, used to emit
	// `instances.parked_min_instances_released` when the floor
	// drops and the idle park actually frees an instance below
	// the previous bound. The aggressive branch's
	// floorByApp > postPark predicate is structurally
	// unsatisfiable (ReapAggressive's own `limit` arithmetic
	// never parks below the floor it was given), so the audit
	// emit lives on the idle path instead — keyed on
	// lastFloorByApp > effectiveFloor AND ≥1 instance was parked
	// by ReapIdle for the app this tick.
	lastFloorByApp map[string]int
	// runningReasonStates is the per-app emission cursor for the customer
	// debugger's "why is this app running?" observations. It is intentionally
	// process-local: the durable event row is the source of truth and a schedd
	// restart may emit one fresh observation.
	runningReasonStates map[string]runningReasonState
	// serviceRolloutRecoveryCursor rotates the durable recovery walk so a
	// permanently unavailable gateway cannot let the oldest eight rollouts
	// monopolise the deployment-reconcile worker slots forever.
	serviceRolloutRecoveryCursor int
	// brokerAccountor (issue #757 / ADR-118 commit 8) — the
	// per-tick broker-egress accounting seam. nil opts out
	// (noop-on-nil semantics; the dispatch hot path guards
	// against nil because tests + pre-commit-8 wiring never
	// reaches this surface). Production wires NewBrokerAccountor
	// via WithBrokerAccountor.
	brokerAccountor BrokerAccountor
	// appPublicAuthModeLookup (ADR-119) is the Loop-level sibling
	// of httpGatewaySynth.appPublicAuthModeLookup. The trigger
	// dispatch tick (postBatch) does NOT go through
	// httpGatewaySynth — it uses l.gatewayHTTPClient directly —
	// so the auth-state lookup + minter are wired here too.
	// nil = every app is treated as "open" (no Authorization
	// header attached). Same nil-safe posture as the synth
	// version; the cmd-side wiring (cmd/schedd/main.go) sets
	// both via WithAppPublicAuthModeLookup + WithMintInternalSvcToken.
	appPublicAuthModeLookup PublicAuthModeLookupFunc
	// mintInternalSvcToken (ADR-119) Loop-level sibling of
	// httpGatewaySynth.mintInternalSvcToken. Same nil-safe
	// posture; nil + internal_only mode = loud warn + the gate
	// 403s on the receiving end.
	mintInternalSvcToken func(appID string) (string, error)

	// jobsDispatched is the FAAS_JOBS_DISPATCH opt-in for the
	// job dispatch tick + stuck-job reaper. When false (the
	// default), both tickers are skipped and queued job_tasks
	// stay in the DB (Mega-1 cluster-wide gate).
	jobsDispatched bool

	// apps serves the reaper's and the scaling-policy observer's app lists
	// (WithAppSnapshot); nil reads the store.
	apps appLister

	// profileCaptureSlots bounds concurrent on-demand profile captures
	// (ADR-1155); allocated on first drain by the loop goroutine.
	profileCaptureSlots chan struct{}

	// workflowsDispatched is the FAAS_WORKFLOWS_ENABLED opt-in for the
	// workflow dispatch tick (ADR-081).
	workflowsDispatched               bool
	workflowScheduleMinute            int64
	workflowFailurePolicyAfter        string
	workflowFailurePolicyNextPass     time.Time
	workflowFailurePolicyPassFailed   bool
	workflowFailurePolicyUncertain    bool
	workflowScheduleAfter             string
	workflowScheduleComplete          bool
	workflowScheduleFailed            bool
	stageWorkflowSchedules            stageWorkflowSchedulePass
	agentSchedules                    agentSchedulePass
	tenantWorkflowScheduleMinute      int64
	tenantWorkflowScheduleAfterApp    string
	tenantWorkflowScheduleAfterTenant string
	tenantWorkflowScheduleFairAfter   *state.FairTenantScheduleCursor
	tenantWorkflowScheduleComplete    bool
	tenantWorkflowScheduleFailed      bool
	workflowOrch                      *WorkflowOrchestrator
	workflowRetention                 *WorkflowRetention
	// triggerAgents admits the runs of agent-target triggers (ADR-20261027090010 §9).
	triggerAgents TriggerAgents

	// databaseMover starts database_move operator intents,
	// databaseRestarter runs database_restart ones and databaseSwitcher
	// database_switchover ones (nil: the database scheduler is not
	// enabled).
	databaseMover     DatabaseMover
	databaseRestarter DatabaseRestarter
	databaseSwitcher  DatabaseSwitcher

	// triggerHealthMu guards triggerHealthLast, the last consumer health row
	// written per trigger (trigger_health_throttle.go).
	triggerHealthMu   sync.Mutex
	triggerHealthLast map[string]triggerHealthWrite
}

func NewLoop(pool *pgxpool.Pool, engine *Engine, log *slog.Logger) *Loop {
	l := &Loop{
		pool: pool, engine: engine, log: log,
		now:                  time.Now,
		flowCounts:           noopFlowCounter{},
		eventRecipientClaims: true,
		cronResume:           make(chan struct{}, 1),
	}
	if engine != nil {
		engine.SetBrokerLagReader(l)
		engine.mu.Lock()
		engine.serviceReconcileSubmit = l.submitServiceRecovery
		engine.workerReconcileSubmit = l.submitWorkerRecovery
		engine.mu.Unlock()
	}
	return l
}

// WithJobsDispatched opts the Loop into the jobs dispatch + reaper
// ticker. Default OFF so the Mega-1 surface stays opt-in behind
// FAAS_JOBS_DISPATCH=1 — the schedd reads the env, then attaches via
// this method. When OFF, dispatchJobsTick + JobReaperTick never fire
// and queued job_tasks just sit in DB (the operator chose this).
func (l *Loop) WithJobsDispatched(enabled bool) *Loop {
	l.jobsDispatched = enabled
	return l
}

// WithAppSnapshot serves the reaper's and the scaling-policy observer's app
// lists from s, which the scale-up, targets and floor triggers share.
func (l *Loop) WithAppSnapshot(s *AppSnapshot) *Loop {
	if s != nil {
		l.apps = s
	}
	return l
}

// appLists returns where the loop's app lists come from.
func (l *Loop) appLists(store state.Store) appLister {
	if l.apps != nil {
		return l.apps
	}
	return store
}

// WithWorkflowsDispatched opts the Loop into the workflow dispatch ticker (ADR-081).
func (l *Loop) WithWorkflowsDispatched(enabled bool) *Loop {
	l.workflowsDispatched = enabled
	return l
}

// WithWorkflowOrchestrator sets the orchestrator instance for workflow dispatch.
func (l *Loop) WithWorkflowOrchestrator(o *WorkflowOrchestrator) *Loop {
	if o != nil {
		o.capabilityAllowed = l.workflowCapabilityAllowed
		o.agentsAllowed = l.agentsCapabilityAllowed
	}
	l.workflowOrch = o
	return l
}

// workflowCapabilityAllowed decides the workflows capability for an app's
// account (ADR-20261023115741).
func (l *Loop) workflowCapabilityAllowed(ctx context.Context, appID string) bool {
	return l.engine.appIDCapabilityAllowed(ctx, appID, "workflows")
}

// agentsCapabilityAllowed decides the agents capability for an app's account
// (ADR-20261027090010): agent-target triggers and runs with an agent step
// are held while it is off.
func (l *Loop) agentsCapabilityAllowed(ctx context.Context, appID string) bool {
	return l.engine.appIDCapabilityAllowed(ctx, appID, "agents")
}

// WithWorkflowRetention attaches the workflow retention cleaner.
func (l *Loop) WithWorkflowRetention(r *WorkflowRetention) *Loop {
	l.workflowRetention = r
	return l
}

// WithAudit attaches the IAM-4 audit seam so the cron-fire path can
// emit a `cron.fired` events row once the dispatch loop has decided
// to fire a cron (i.e. after the boundary guard AND the suspended-
// account guard). nil opts out (legacy / tests that don't care about
// the audit row).
func (l *Loop) WithAudit(a *audit.Auditor) *Loop {
	l.audit = a
	return l
}

// WithWatchdog attaches the §6.1 watchdog (commit 3). Tests can skip
// it by not calling this; the watchdog field stays nil and Run's
// 4th ticker simply never fires a case. Production cmd/schedd wires
// the real Watchdog from the existing engine deps so the watchdog
// shares the same store / engine / clock as the rest of the loop.
func (l *Loop) WithWatchdog(w *Watchdog) *Loop {
	l.watchdog = w
	return l
}

// MainLoopName is the Liveness loop name Run beats on every select
// iteration. MainLoopBudget is its stall budget.
//
// ADR-191 moved Prime and the four reconcile arms onto the bounded work
// pool, and its amendments moved the reaper tick and then the explicit
// app_wake and runtime_config_restart deliveries, which now claim and settle
// their outbox rows on the worker (explicit_wake.go). No arm left on this
// goroutine boots a VM in the normal case, so 60 s stays a generous ceiling
// — down from the 180 s the loop needed when a Scale-plan Prime ran here.
//
// The prime path can still land inline when all four prime slots are
// busy (workSpecs: overflowInline, because dropping strands a
// deployment in `snapshotting`). That is rare, bounded by
// SnapshotTimeout, and a watchdog restart is the correct outcome if it
// somehow exceeds a minute — the daemon has stopped scheduling either
// way.
const (
	MainLoopName   = "main"
	MainLoopBudget = 60 * time.Second
)

// WithLiveness (ADR-190) attaches the daemon's Liveness registry.
// Run registers MainLoopName with MainLoopBudget and beats it at the
// top of every select iteration, so a handler that blocks the single
// notify goroutine (the 2026-09-03 PauseAndSnapshot wedge) stops the
// beat and the systemd watchdog restarts schedd. nil opts out.
func (l *Loop) WithLiveness(lv *wire.Liveness) *Loop {
	l.liveness = lv
	return l
}

// beatMain is the nil-safe Beat used inside Run.
func (l *Loop) beatMain() { l.liveness.Beat(MainLoopName) }

// WithRetention attaches the §17 retention sweep (PR #74). Same opt-out
// shape as WithWatchdog: nil means no ticker fires the retention case.
// Production wires NewRetention(store, log); the default retention
// window + interval live in pkg/api/limits.
func (l *Loop) WithRetention(r *Retention) *Loop {
	l.retention = r
	return l
}

// WithDeadLetterRetention attaches the unified Failed Events projection
// retention sweep. It shares the hourly retention ticker with instance and
// workflow history cleanup.
func (l *Loop) WithDeadLetterRetention(r *DeadLetterRetention) *Loop {
	l.deadLetterRetention = r
	return l
}

// WithInvocationsRetention attaches the ADR-134 PR-B invocations
// sweep: deletes rows whose result_retention_until has passed and
// transitions (pending|dispatching) rows whose deadline_at has
// passed to dead_letter. Same nil-skip semantics as WithRetention.
func (l *Loop) WithInvocationsRetention(r *InvocationsRetention) *Loop {
	l.invocationsRetention = r
	return l
}

// WithTriggersRetention attaches the ADR-134 PR-E trigger_records
// retention sweep. Same nil-skip semantics as WithInvocationsRetention.
func (l *Loop) WithTriggersRetention(r *TriggersRetention) *Loop {
	l.triggersRetention = r
	return l
}

// WithAppDeleteSubscriber attaches the ADR-098 app_delete handler
// that evicts any in-flight wake for a deleted app via the wake
// coordinator (Engine.wakeCoord.Forget). The notification is
// consumed off the loop's existing LISTEN (db.NotifyAppDelete is
// added to the channel list below), so this option costs zero
// additional pgxpool connections — the same zero-cost pattern used
// for NotifyCronRunNow above (PR-D / issue #791).
//
// nil = no dispatch (tests / opt-out). nil is safe because the
// notify channel is still LISTENed (Postgres accepts unknown
// channels silently); handleNotification just no-ops on
// NotifyAppDelete when the field is nil.
func (l *Loop) WithAppDeleteSubscriber(d *AppDeleteSubscriber) *Loop {
	l.appDelete = d
	return l
}

// WithPrivateNetworkAttachmentSubscriber attaches the durable private-route
// detach handler to the loop's existing LISTEN connection. The same handler
// is used by the outbox replay worker, so a failed cleanup remains retryable.
func (l *Loop) WithPrivateNetworkAttachmentSubscriber(s *PrivateNetworkAttachmentSubscriber) *Loop {
	l.privateNetwork = s
	return l
}

// WithPrivateNetworkPolicySubscriber attaches the durable network policy
// convergence handler to the loop's existing LISTEN connection and replay
// worker.
func (l *Loop) WithPrivateNetworkPolicySubscriber(s *PrivateNetworkPolicySubscriber) *Loop {
	l.privateNetworkPolicy = s
	return l
}

// WithPrivateNetworkPeeringSubscriber attaches the durable peering mutation
// handler to the loop's existing LISTEN connection. The same handler is used
// by the outbox replay worker so delete withdrawals remain retryable.
func (l *Loop) WithPrivateNetworkPeeringSubscriber(s *PrivateNetworkPeeringSubscriber) *Loop {
	l.privateNetworkPeering = s
	return l
}

// WithPrivateNetworkFabricDeletionSubscriber attaches the durable node-local
// fabric teardown handler used after a Gregale-owned network is deleted.
func (l *Loop) WithPrivateNetworkFabricDeletionSubscriber(s *PrivateNetworkFabricDeletionSubscriber) *Loop {
	l.privateNetworkDelete = s
	return l
}

// WithHeartbeat attaches the per-node liveness sweep (issue #97 /
// ADR-025 axis 3, PR #114). Same nil-skip semantics as the
// watchdog + retention tickers — production cmd/schedd wires
// sched.NewHeartbeat(store, vmmRouter, log); tests inject a fake
// or skip. The interval lives on the Heartbeat itself
// (DefaultHeartbeatInterval = 30s; overridable for tests).
func (l *Loop) WithHeartbeat(h *Heartbeat) *Loop {
	l.heartbeat = h
	return l
}

// WithDiskDrift attaches the read-only /srv/fc/snap vs DB drift
// sweep (PR scale-out readiness #3). Same nil-skip semantics as
// WithHeartbeat: nil means the ticker block in Run is skipped, the
// select case never fires, and the counter stays at zero. Production
// cmd/schedd wires sched.NewDiskDrift(store, log).WithMetrics(ops);
// tests inject a fake or skip. Cadence is api.DefaultDiskDriftInterval
// (1h) — same hourly cadence as WithRetention so the two sweeps
// fire on aligned boundaries. The sweep is diagnostic only (never
// writes, never follows symlinks, never repairs); operators read
// rate(snapshot_disk_drift_total[5m]) and alert on a non-zero rate.
func (l *Loop) WithDiskDrift(d *DiskDrift) *Loop {
	l.diskDrift = d
	return l
}

// InstanceStatsPoller is the narrow interface the Loop's per-tick
// instance-stats worker exposes (issue #170 / PR-A). Production
// wires *instancestats.Poller; tests inject a fake. The interface
// lives here — not in pkg/sched/instancestats — to avoid the
// import cycle "instancestats → sched → instancestats" the
// existing flowcount pattern established (the interface is the
// contract the Loop reads; the concrete type lives behind it).
type InstanceStatsPoller interface {
	Tick(ctx context.Context) error
	TickInterval() time.Duration
}

// InstanceActivity is the fresh, per-instance request state the reaper needs.
// The deliberately small DTO lets the concrete stats reader publish one O(N)
// snapshot without exposing its broader metrics model to lifecycle policy.
type InstanceActivity struct {
	Inflight    int64
	LastRequest time.Time
	// ResidentMB is the instance's cgroup memory; 0 when unmeasured.
	ResidentMB int
	// IdleLadderLevel is the idle ladder level vmmd reports
	// (ADR-20261107122928); 0 is running.
	IdleLadderLevel int
}

// InstanceActivityReader is the narrow reaper-facing view of VMMD activity.
// It lives in pkg/sched to avoid a sched -> instancestats dependency. The
// concrete *instancestats.Reader omits stale rows, so absence falls back to
// durable timestamps rather than being misread as a current zero.
type InstanceActivityReader interface {
	SnapshotActivity(now time.Time) map[string]InstanceActivity
}

// WithInstanceStats attaches the per-instance metrics poller
// (issue #170 / PR-A). Same nil-skip semantics as the heartbeat
// ticker — production wires instancestats.NewPoller(...); tests
// inject a fake or skip. The interval lives on the poller itself
// (instancestats.DefaultStatsInterval = 200 ms — 5 Hz, the 250 ms
// spike-capture acceptance gate). The reader the poller populates
// is the canonical seam #171 (reaper scale-down bias) and #169
// (reactive scale-up trigger) will read from.
func (l *Loop) WithInstanceStats(p InstanceStatsPoller) *Loop {
	l.instStats = p
	return l
}

// WithInstanceActivity attaches the reader populated by the instance-stats
// poller. Keeping this separate from InstanceStatsPoller preserves the narrow
// ticker contract and lets tests inject either concern independently.
func (l *Loop) WithInstanceActivity(r InstanceActivityReader) *Loop {
	l.instanceActivity = r
	return l
}

// WithGatewaySynth wires the gateway-internal RPC client the cron
// dispatch loop uses. Production calls this from cmd/schedd after
// dialing the gateway socket; tests inject a recording stub.
func (l *Loop) WithGatewaySynth(g GatewaySynth) *Loop {
	l.gateway = g
	return l
}

// WithGatewayHTTPClient wires the HTTP transport used by the ESM
// batch dispatcher (issue #757 / ADR-100, commit #14). The cron
// path uses WithGatewaySynth above (RPC over unix socket); the
// trigger dispatch path posts JSON envelopes to the gateway's
// /v1/invocations:dispatch_batch endpoint over plain HTTP. The
// reason for the split is that the batch endpoint reuses the
// existing gateway HTTP server's mux (no separate dial needed).
//
// baseURL must include scheme + host + port but NOT a trailing
// slash (postBatch concatenates "/v1/invocations:dispatch_batch").
// nil opts out (tests that don't exercise the dispatch tick).
func (l *Loop) WithGatewayHTTPClient(client *http.Client, baseURL string) *Loop {
	if client != nil {
		instrumented := *client
		instrumented.Transport = dependencytrace.NewDependencyTransport(client.Transport,
			attribute.String("gregale.dependency.type", "platform_internal"),
			attribute.String("gregale.dependency.kind", "trigger_dispatch"),
		)
		client = &instrumented
	}
	l.gatewayHTTPClient = client
	l.gatewayBaseURL = baseURL
	return l
}

func (l *Loop) WithTriggerSecretIdentities(identities []*agekey.Identity) *Loop {
	l.triggerSecretIdentities = append([]*agekey.Identity(nil), identities...)
	return l
}

// TriggerConfigOpener opens a broker trigger's config with its credentials
// by reference (app, trigger), somewhere other than this node.
type TriggerConfigOpener func(ctx context.Context, appID, triggerID string) (json.RawMessage, error)

// WithTriggerConfigOpener makes broker pollers take their credentials from
// open (the control plane's secretd, ADR-20261110210000 slice 3g) instead of
// opening the stored config with this node's identities. Broker triggers are
// polled only by the app's owner, which secretd authorizes.
func (l *Loop) WithTriggerConfigOpener(open TriggerConfigOpener) *Loop {
	l.triggerConfigOpener = open
	return l
}

// WithAppPublicAuthModeLookup (ADR-119) arms the Loop-level
// mode lookup that postBatch consults before posting the
// trigger batch envelope. Mirror of
// httpGatewaySynth.WithAppPublicAuthModeLookup (loop.go:1925);
// the trigger dispatch path uses gatewayHTTPClient directly
// rather than the GatewaySynth interface, so the lookup lives
// on Loop too. nil = every app treated as "open".
func (l *Loop) WithAppPublicAuthModeLookup(lookup PublicAuthModeLookupFunc) *Loop {
	l.appPublicAuthModeLookup = lookup
	return l
}

// WithMintInternalSvcToken (ADR-119) arms the Loop-level JWT
// minter that postBatch calls when the app is in
// 'internal_only' mode. Mirror of
// httpGatewaySynth.WithMintInternalSvcToken; the trigger
// dispatch path is the third outbound surface that needs the
// JWT (after SynthesizeRequest + Invoke). nil = the gate would
// 403 every internal_only batch — surfaced as a loud warn so
// an operator sees the misconfig.
func (l *Loop) WithMintInternalSvcToken(mint func(appID string) (string, error)) *Loop {
	l.mintInternalSvcToken = mint
	return l
}

// WithClock swaps the time source. Tests use it to advance through cron
// boundaries deterministically; production leaves the default.
// WithBrokerAccountor attaches the per-tick broker-egress
// accounting seam (issue #757 / ADR-118 commit 8). nil opts
// out: the dispatch hot path guards against a nil accountor
// and silently drops the byte count (the noop semantics). The
// default constructed by NewLoop is noopBrokerAccountor{}; the
// production wiring is
//
//	NewLoop(...).WithBrokerAccountor(
//	    NewBrokerAccountor(BrokerEgressConfig{...}),
//	)
//
// …called from cmd/schedd after FAAS_BROKER_EGRESS_MBIT is
// read from the env.
func (l *Loop) WithBrokerAccountor(b BrokerAccountor) *Loop {
	l.brokerAccountor = b
	return l
}

func (l *Loop) WithClock(now func() time.Time) *Loop {
	if now != nil {
		l.now = now
	}
	return l
}

// FlowCounter is the slice of "open TCP flow count by instance" the
// reaper uses to gate idle parking (spec §17 G7). Production injects a
// conntrack reader in PR-B; the default noopFlowCounter returns 0 for
// every instance, preserving the prior LastRequest-only behaviour.
type FlowCounter interface {
	Open(ctx context.Context, instanceID string) (int64, error)
}

// noopFlowCounter is the default FlowCounter. Used until PR-B wires a
// real reader; keeps ReapIdle's G7 rule inert.
type noopFlowCounter struct{}

func (noopFlowCounter) Open(_ context.Context, _ string) (int64, error) { return 0, nil }

// WithFlowCounter wires the conntrack-derived "open flows per
// instance" source (spec §17 G7). Tests inject a fake to drive table
// cases for the reaper's skip-when-busy rule; production wires a
// real conntrack reader once that lands. Nil/inert callers leave
// the noop default in place.
func (l *Loop) WithFlowCounter(fc FlowCounter) *Loop {
	if fc != nil {
		l.flowCounts = fc
	}
	return l
}

// WithInboundFlowsOnly wires the switch that makes G7 count only inbound
// flows (ADR-20261107122928 amendment 10). Nil leaves every open flow
// counted.
func (l *Loop) WithInboundFlowsOnly(enabled func() bool) *Loop {
	l.inboundFlowsOnly = enabled
	return l
}

// openFlows is the G7 open flow count for instance. With the inbound-only
// switch on it is the count of flows a peer opened toward the instance, so
// connections the guest holds open itself (an agent dialing home, an idle
// database pool) no longer keep it out of idle parking. Where the node does
// not split flows by direction it is the total, as with the switch off.
func (l *Loop) openFlows(ctx context.Context, instance string) (int64, error) {
	if l.inboundFlowsOnly != nil && l.inboundFlowsOnly() {
		if counter, ok := l.flowCounts.(flowcount.InboundCounter); ok {
			if inbound, err := counter.OpenInbound(ctx, instance); err == nil {
				return inbound, nil
			}
		}
	}
	return l.flowCounts.Open(ctx, instance)
}

// WithOpsMetrics attaches the per-daemon Prometheus bundle to the
// loop. Mirrors Engine.WithOpsMetrics so schedd wires a single
// *wire.OpsMetrics to both. Nil is safe — observers no-op on a
// nil receiver (the loop reads the field defensively too).
func (l *Loop) WithOpsMetrics(ops *wire.OpsMetrics) *Loop {
	if l.ops == ops {
		return l
	}
	if l.primeMetrics != nil && l.ops != nil && l.ops.Registry() != nil {
		l.ops.Registry().Unregister(l.primeMetrics)
	}
	if l.cronMetrics != nil && l.ops != nil && l.ops.Registry() != nil {
		l.ops.Registry().Unregister(l.cronMetrics)
	}
	l.ops = ops
	l.primeMetrics = nil
	l.cronMetrics = nil
	if ops != nil && ops.Registry() != nil {
		l.primeMetrics = newSnapshotPrimeMetrics(ops.Registry())
		l.cronMetrics = newCommandCronMetrics(ops.Registry())
	}
	return l
}

// WithScaleUp attaches the per-app reactive scale-up trigger
// (issue #169 / #172, pkg/sched/scaleup). Nil opts out (the
// scaleupTick arm of Run's select never fires). Production wires
// the real trigger from cmd/schedd after the Engine + Store + (PR
// #205) instancestats.Reader are available; tests inject a manual
// ticker or skip via nil. The trigger's own Interval() governs the
// cadence — same opt-out shape as WithHeartbeat / WithWatchdog.
func (l *Loop) WithScaleUp(t *scaleup.Trigger) *Loop {
	l.scaleup = t
	return l
}

// WithTargets (PR-C, issue #462) attaches the per-app
// concurrent_requests target scale-up trigger. Reads
// InstatsReader.MaxInflightForApp and compares against
// ScalingPolicy.Target.Value per app. Distinct from the RPS/CPU
// scale-up trigger (scaleup.Trigger), which is unchanged. Nil opts
// out — the targetsTick arm of Run's select never fires.
// Production wires NewTargets(store, reader, ledger, engine, ops)
// from cmd/schedd after the InstatsReader is available; tests skip
// via nil. The trigger's own Interval() governs the cadence.
func (l *Loop) WithTargets(t *targets.Trigger) *Loop {
	l.targets = t
	if t != nil {
		t.WithBrokerLagReader(l)
	}
	return l
}

// WithFloor (issue #557 / ADR-071) attaches the proactive
// min-instances floor reconciler. The trigger walks every app the
// schedd owns each tick and admits instances up to the effective
// min_instances floor (max of legacy column + ScalingPolicy jsonb).
// Nil opts out — the floorTick arm of Run's select never fires. The
// trigger's own Interval() governs the cadence (default
// api.FloorDecisionIntervalSeconds = 1s). Distinct from WithScaleUp
// and WithTargets: those are reactive (RPS / CPU / inflight signal);
// the floor trigger is proactive — it runs regardless of traffic
// because the customer's SLA is "min N resident at all times".
func (l *Loop) WithFloor(t *floor.Trigger) *Loop {
	l.floor = t
	return l
}

// WithPrewarm attaches the durable scheduled/predicted demand-window
// reconciler. Nil opts out; the trigger's own interval controls the ticker.
func (l *Loop) WithPrewarm(t *prewarm.Trigger) *Loop {
	l.prewarm = t
	return l
}

// WithRecentLoad attaches the per-app rolling-window RPS mirror
// (issue #171, pkg/sched/recentload). Nil opts out — the
// recentLoadTick arm of Run's select never fires AND the
// runReaper aggressive block is skipped. Production wires the
// mirror from cmd/schedd after the wire.PromScraper is available;
// tests inject a stub or skip via nil. The mirror's own cadence
// (1 s) governs the tick — same opt-out shape as WithScaleUp /
// WithHeartbeat / WithWatchdog.
func (l *Loop) WithRecentLoad(r *recentload.RecentLoad) *Loop {
	l.recentLoad = r
	return l
}

// WithReaperAggressive toggles the issue #171 aggressive-reaper
// scale-down path. Production defaults to ON; the cfg flag lets
// operators disable in-place if a regression surfaces. Mirrors the
// WithWatchdog / WithScaleUp nil-toggle shape. Reads as
// `WithReaperAggressive(true)` to enable, `WithReaperAggressive(false)`
// to keep the mirror wired (for telemetry) but skip the
// runReaper aggressive block.
func (l *Loop) WithReaperAggressive(enabled bool) *Loop {
	l.reaperAggressive = enabled
	return l
}

// WithReaperParkCap sets the per-app per-tick park cap used by the
// aggressive path (issue #171). Zero falls back to
// MaxParksPerTickPerApp (= 8) at evaluation time. The cap prevents
// one tick from blocking the reaper for `cap × ~150 ms` during a
// sudden-scale-down storm.
func (l *Loop) WithReaperParkCap(cap int) *Loop {
	l.reaperParkCap = cap
	return l
}

// WithLivenessWindow attaches the per-deployment liveness-restart
// tracker (issue #554 / ADR-078). The Engine calls
// LivenessWindow.RecordRestart synchronously on every
// DestroyForLivenessFailure; the trigger here is a no-tick seam —
// the in-memory ring is its own bookkeeping. The Loop wires the
// window so cmd/schedd can construct it once and share the same
// pointer between Engine.WithLivenessWindow and Loop.WithLivenessWindow.
// Nil opts out (Engine.WithLivenessWindow not called either;
// DestroyForLivenessFailure skips the ParkDeployment step). Production
// wires sched.NewLivenessWindow(api.DefaultLivenessWindowSeconds,
// api.DefaultLivenessMaxRestarts).
func (l *Loop) WithLivenessWindow(w *LivenessWindow) *Loop {
	l.livenessWindow = w
	return l
}

// WithMigratingWatchdog attaches the Tier A6 / ADR-067
// wedged-migration self-healer. Mirrors the nil-skip semantics
// of WithWatchdog / WithHeartbeat: a nil watchdog means the
// select arm in Run never fires. Production cmd/schedd wires
// the real MigratingWatchdog from the engine deps so the
// watchdog shares the same store / engine / clock as the rest
// of the loop. The watchdog's own interval governs the cadence
// (default api.MigratingWatchdogIntervalSeconds = 1s, overridable
// via FAAS_MIGRATING_WATCHDOG_INTERVAL_SECONDS).
func (l *Loop) WithMigratingWatchdog(w *MigratingWatchdog) *Loop {
	l.migratingWatchdog = w
	return l
}

// WithDeadNodeReconciler attaches the stale-RUNNING billing-leak
// self-healer. Mirrors WithMigratingWatchdog's nil-skip semantics:
// a nil reconciler means the select arm in Run never fires. Production
// cmd/schedd wires sched.NewDeadNodeReconciler from the engine deps
// so the sweeper shares the same store / engine / clock as the rest
// of the loop. Cadence is the reconciler's own interval (default
// api.DeadNodeReconcilerIntervalSeconds = 30 s, overridable via
// FAAS_DEAD_NODE_RECONCILER_INTERVAL_SECONDS). The 30 s cadence is
// deliberately coarser than the §6.1 watchdog's 1 s tick: the
// staleness window this sweeper enforces is 120 s (api.DeadNode-
// ReconcilerStalenessSeconds), so a 1 s tick would issue ~120
// no-op queries per node death before any row is even eligible.
// WithDatabaseMover attaches the native database scheduler's moves
// (ADR-1027) for database_move operator intents. Without one those intents
// fail: the database scheduler is not enabled on this schedd.
func (l *Loop) WithDatabaseMover(m DatabaseMover) *Loop {
	l.databaseMover = m
	return l
}

// WithDatabaseRestarter attaches the native database scheduler's in-place
// restarts (ADR-1027) for database_restart operator intents. Without one
// those intents fail.
func (l *Loop) WithDatabaseRestarter(r DatabaseRestarter) *Loop {
	l.databaseRestarter = r
	return l
}

// WithDatabaseSwitcher attaches the native database scheduler's planned
// switchovers (ADR-1027) for database_switchover operator intents.
// Without one those intents fail.
func (l *Loop) WithDatabaseSwitcher(sw DatabaseSwitcher) *Loop {
	l.databaseSwitcher = sw
	return l
}

func (l *Loop) WithDeadNodeReconciler(r *DeadNodeReconciler) *Loop {
	l.deadNodeReconciler = r
	return l
}

// WithInstanceDivergence attaches the ADR-191 sweep that finds live rows
// the owning vmmd is not reporting. Same nil-skip semantics as the
// dead-node reconciler: nil means no ticker arm fires and the counter
// stays at zero. The two sweeps cannot collide — this one acts only on
// nodes that reported, the other only on nodes that went silent.
func (l *Loop) WithInstanceDivergence(r *DeadNodeReconciler) *Loop {
	l.instanceDivergence = r
	return l
}

// WithAdoptionReports attaches the pass that applies restarted vmmds'
// adoption reports (vmmd restart adoption ADR §3). nil opts out. Each tick
// runs off the loop: a pass may wait on vmmd cleanup calls.
func (l *Loop) WithAdoptionReports(r *DeadNodeReconciler) *Loop {
	l.adoptionReports = r
	return l
}

// Run blocks until ctx is cancelled. It owns three event sources: the LISTEN
// subscriber, the reaper tick, and the cron tick.
func (l *Loop) Run(ctx context.Context) error {
	stopCronObservation := l.startCommandCronObservation(ctx)
	defer stopCronObservation()
	stopPrimeObservation := l.startSnapshotPrimeObservation(ctx)
	defer stopPrimeObservation()
	// F-11: SubscribeWithReconnect wraps Subscribe with exponential backoff
	// (100ms → 5s cap) and re-acquires the LISTEN connection across pg
	// restarts. The outer channel never closes on conn drop — only ctx
	// cancel can stop this loop. Prior `notif, ok := <-` would have
	// exited cleanly the instant the LISTEN conn died, leaving the daemon
	// alive (systemd Restart=on-failure doesn't catch clean exits) but
	// inert. schedd is now a long-running aware subscriber.
	notif, err := db.SubscribeWithReconnect(ctx, l.pool, []string{
		db.NotifyAppChanged,
		db.NotifyAppWake,
		db.NotifyRuntimeConfigRestart,
		db.NotifyDeploymentChanged,
		db.NotifySnapshotPrime,
		db.NotifyLayerPublished,                  // ADR-038 amendment 2026-11-17: verify a layer before its prime.
		db.NotifyCronRunNow,                      // PR-D / issue #791: multiplexed on the cron loop's existing LISTEN; zero extra pool connections.
		db.NotifyAppDelete,                       // ADR-098: multiplexed on the cron loop's existing LISTEN; same zero-cost pattern as NotifyCronRunNow. Saves a 7th long-term pool subscriber (the standalone one tipped pool.MaxConns=8 over the edge and starved the async-invoke drain's BeginTx under e2e query bursts).
		db.NotifyJobChanged,                      // issue #1184: wake job dispatch and reconcile cancelled task VMs on the existing LISTEN.
		db.NotifyPrivateNetworkAttachmentChanged, // durable detach cleanup; replayed if this LISTEN delivery is missed.
		db.NotifyPrivateNetworkChanged,           // durable network policy/peering mutation; replayed if this LISTEN delivery is missed.
		db.NotifyEventPublished,                  // Workstream B event matcher/fanout wakeup.
		// PR #1099 P2 redesign: multiplexed onto the existing
		// LISTEN. Same zero-cost pattern as NotifyCronRunNow +
		// NotifyAppDelete; one LISTEN connection, one multiplexed
		// handler arm, one extra safety ticker. No additional
		// pool subscriber.
		db.NotifyOperatorIntent,
		db.NotifyProfileCapture,         // ADR-1155: on-demand profile capture queued by apid.
		db.NotifyInstanceFailureRelayed, // issue #3359: vmmd reports relayed by the hosting schedd to the app's owner.
		db.NotifyFrameworkReadyRelayed,  // Hunt 14 H14-104: framework-ready receipts on the same route.
	}, l.log)
	if err != nil {
		if ctx.Err() != nil {
			// Stopped before the first LISTEN came up: a clean drain,
			// not a failed start.
			return nil
		}
		return err
	}
	// SubscribeWithReconnect owns its own cancel via the deferred
	// goroutine inside the wrapper; we close by ending ctx.

	// PR-D / issue #791: drain any cron_fire_now_requests rows that
	// survived a schedd bounce. Postgres re-fires the LISTEN channels
	// immediately on connection establish, but fire-now rows are a
	// TABLE source of truth — the LISTEN is just a wakeup — so we
	// sweep once on startup to bound the post-restart latency at ~1
	// round-trip rather than waiting for the 60s safety tick.
	l.failInterruptedFireNowRequests(ctx)
	l.drainPendingFireNowRequests(ctx)

	// PR #1099 P2 redesign: drain any operator_intents rows that
	// survived a schedd bounce. Same defense-in-depth pattern as
	// the fire-now drain above — operator actions are time-
	// sensitive (the on-call is paged) so bounding post-restart
	// latency at ~1 round-trip matters.
	l.drainPendingOperatorIntents(ctx)
	// ADR-1155: fail captures interrupted by a schedd bounce and start any
	// queued while it was down.
	l.drainProfileCaptures(ctx)

	// PR-#TBD / C5: run the completeness tick once at startup so
	// the gauge surfaces a real value at t=0 instead of the
	// pre-instantiation default of 1.0 (vacuous truth). Cheap —
	// two SELECTs over partial indexes — and bounded by the
	// completeness ticker that fires every 60s afterward.
	l.runOperatorIntentCompletenessTick(ctx)

	// Service rollout rows are the durable recovery ledger for a routing
	// handoff. Reconcile once at startup so a schedd exit between publishing
	// weights, collecting gateway acknowledgements, draining requests, and
	// finalising does not strand the rollout until another deployment event.
	l.runServiceRolloutRecovery(ctx)

	reaperT := time.NewTicker(10 * time.Second)
	defer reaperT.Stop()
	reservationAuditT := time.NewTicker(reservationAuditInterval)
	defer reservationAuditT.Stop()
	cronTicks := minuteTicks(ctx, time.Now)
	// Fire-now safety ticker (PR-D / issue #791). 60s cadence
	// mirrors pkg/sched/fire_now.go::fireNowSafetyTick: when a
	// NotifyCronRunNow delivery is dropped (Postgres bounce, network
	// blip), the pending rows survive in the table and this ticker
	// re-claims them. An operator-initiated action waiting up to
	// 60s for recovery is acceptable.
	fireNowT := time.NewTicker(fireNowSafetyTick)
	defer fireNowT.Stop()
	// Operator-intent safety ticker (PR #1099 P2 redesign).
	// 30s cadence (vs fire-now's 60s) because operator recovery
	// primitives are time-sensitive: an SRE on the incident
	// bridge expects the action to take effect within a minute,
	// not two. Mirrors pkg/sched/operator_intent_subscriber.go::
	// operatorIntentSafetyTick.
	operatorIntentT := time.NewTicker(operatorIntentSafetyTick)
	defer operatorIntentT.Stop()
	profileCaptureT := time.NewTicker(profileCaptureSafetyTick)
	defer profileCaptureT.Stop()
	// Operator-intent completeness ticker (PR-#TBD / C5). 60s
	// cadence — drives the gauge
	// operatorActionTraceCompletenessRatio and the counter
	// operatorIntentOutcomeMissingTotal that
	// /v1/admin/obs/health surfaces. Slower than the safety
	// tick because the queries are read-only and window-
	// aggregated; a 60s sweep is enough resolution for the
	// 5-minute trace_id coverage gauge. Defined in
	// operator_intent_completeness.go alongside the body.
	operatorIntentCompletenessT := time.NewTicker(operatorIntentCompletenessTick)
	defer operatorIntentCompletenessT.Stop()
	// Watchdog ticker (commit 3, spec §6.1). 1s cadence matches the
	// spec's "per-second" granularity for catching stuck rows before
	// they pin a ledger reservation for the full 30s cold-boot
	// budget. nil watchdog skips this ticker entirely so the test
	// surface stays green without a watchdog dependency.
	var watchdogT *time.Ticker
	if l.watchdog != nil {
		watchdogT = time.NewTicker(DefaultWatchdogInterval)
		defer watchdogT.Stop()
	}
	// Retention ticker (PR #74, spec §17 follow-up). Default cadence
	// is hourly (pkg/api.DefaultRetentionInterval) — the sweep itself
	// reads now-30d, so hourly granularity means a row that crossed
	// the threshold gets DELETED within the next hour. nil retention
	// skips this ticker entirely.
	//
	// First-fire is intentionally DEFERRED one minute after startup
	// (retentionFirstFireDelay). A bare time.NewTicker fires once
	// immediately, which on a fresh deploy would race the §6.1
	// watchdog's first sweep and delete any rows the backfill
	// (migration 00017) anchored to a now()-based terminal_at before
	// the watchdog has had a chance to stamp its first batch.
	var retentionT *time.Ticker
	var retentionFirst <-chan time.Time
	if l.retention != nil || l.deadLetterRetention != nil {
		t := time.NewTicker(api.DefaultRetentionInterval)
		defer t.Stop()
		retentionT = t
		delay := time.NewTimer(retentionFirstFireDelay)
		defer delay.Stop()
		retentionFirst = delay.C
	}
	// ADR-134 PR-B: invocations retention + deadline-breach sweep.
	// 60s cadence matches the cron sweep (cronTicks below); both
	// sweeps are read-only SELECTs over partial indexes and cost
	// single-digit ms each. nil = no ticker fires the case.
	var invocationsRetentionT *time.Ticker
	if l.invocationsRetention != nil {
		invocationsRetentionT = time.NewTicker(60 * time.Second)
		defer invocationsRetentionT.Stop()
	}
	// ADR-134 PR-E: trigger_records retention sweep. 5-minute
	// cadence — terminal trigger_records are produced at a much
	// lower rate than terminal invocations (every batch creates
	// one row, not one row per event), so a 5-min sweep is
	// plenty resolution. nil = opt out.
	var triggersRetentionT *time.Ticker
	if l.triggersRetention != nil {
		triggersRetentionT = time.NewTicker(5 * time.Minute)
		defer triggersRetentionT.Stop()
	}
	// Heartbeat ticker (issue #97 / ADR-025 axis 3, PR #114).
	// Per-node liveness sweep: ping each active compute_node,
	// stamp last_heartbeat_at on success or flip active=false
	// on failure. Default cadence DefaultHeartbeatInterval
	// (30s); production cmd/schedd wires NewHeartbeat with the
	// RoutedVMM, tests inject a fake or skip via nil. The ticker
	// fires immediately on construction — a freshly-started
	// schedd stamps the synthetic default-local row's heartbeat
	// without a 30s gap on cold start.
	var heartbeatT *time.Ticker
	if l.heartbeat != nil {
		interval := l.heartbeat.Interval
		if interval <= 0 {
			interval = DefaultHeartbeatInterval
		}
		heartbeatT = time.NewTicker(interval)
		defer heartbeatT.Stop()
		// Establish a fresh liveness baseline before the first interval
		// elapses. This is also important for recovery: a just-started
		// schedd must be able to notice a node that is already back without
		// waiting for the full heartbeat cadence.
		l.runHeartbeat(ctx)
	}
	// Disk-drift sweep ticker (PR scale-out readiness #3). Hourly
	// cadence (api.DefaultDiskDriftInterval = 1h) aligns with the
	// retention sweep's hourly tick so the two read-only sweeps
	// fire on the same wall-clock minute and operators see a
	// coordinated batch. The ticker fires once immediately on
	// construction — same first-fire shape as the heartbeat path
	// above, not the deferred-first-fire shape of the retention
	// ticker; the drift sweep is idempotent (read-only + per-file
	// counter) so an immediate first fire doesn't risk racy
	// backfill semantics like retention's. nil diskDrift skips the
	// ticker entirely (the diskDriftTick helper returns nil for a
	// nil ticker; the select case below never fires).
	var diskDriftT *time.Ticker
	if l.diskDrift != nil {
		diskDriftT = time.NewTicker(api.DefaultDiskDriftInterval)
		defer diskDriftT.Stop()
	}
	// Instance-stats poller ticker (issue #170 / PR-A). Per-Tick
	// sweep: enumerate live instances + active compute_nodes,
	// project the persistent node telemetry snapshot, replace the Reader
	// snapshot, and emit the wire rollup. A legacy fresh-dial fallback remains
	// available for fixtures that do not wire the stream cache. Default cadence
	// instancestats.DefaultStatsInterval (200 ms — 5 Hz). The
	// ticker is constructed BEFORE the first Tick (below) so
	// the first sample lands at t=0 instead of t=Interval — a
	// documented correction to the heartbeat loop's
	// "first sample at t=Interval" behaviour. nil poller skips
	// the ticker entirely (tests + run-without-metrics mode).
	var instStatsT *time.Ticker
	if l.instStats != nil {
		interval := l.instStats.TickInterval()
		if interval <= 0 {
			// Defensive: the poller is contract-bound to
			// return a positive interval, but a test that
			// injects a stub returning 0 must not hang on
			// time.NewTicker(0). Fall back to the package
			// default — the same one the poller would use.
			interval = 200 * time.Millisecond
		}
		instStatsT = time.NewTicker(interval)
		defer instStatsT.Stop()
	}
	// First Tick at t=0 (issue #170 / PR-A). Heartbeat uses
	// time.NewTicker's "fires immediately on construction" property
	// to land its first sample at t=0; the stats poller can't rely
	// on the same — its 200 ms cadence is much shorter and a
	// spurious first fire would burn a dial cycle on every restart.
	// Call Tick directly so the first sample lands deterministically.
	if l.instStats != nil {
		l.runInstanceStats(ctx)
	}
	// Scheduler policy is read directly from apps by the scale-up, target,
	// floor, and reaper loops. Keep a durable observation watermark so policy
	// status can tell that this schedd has loaded the latest revision. The
	// periodic read repairs missed app_changed notifications and is separate
	// from deployment lifecycle; it never creates or modifies a deployment.
	var scalingPolicyObservationTick <-chan time.Time
	if l.hasScalingPolicyObservationStore() {
		t := time.NewTicker(state.AppScalingPolicyObservationInterval)
		defer t.Stop()
		scalingPolicyObservationTick = t.C
		l.runScalingPolicyObservation(ctx)
	}
	// Scale-up trigger ticker (issue #169 / #172).
	// Per-app reactive scale-up: every Interval() seconds, run
	// the trigger's Tick so a hot RPS / CPU signal can pre-empt
	// the request-driven wake path. Default cadence 1s
	// (api.ScaleUpDecisionIntervalSeconds); the trigger supervises
	// its own nil-safety so a nil trigger never fires the case.
	var scaleupT *time.Ticker
	if l.scaleup != nil {
		interval := l.scaleup.Interval()
		if interval <= 0 {
			interval = api.ScaleUpDecisionIntervalSeconds * time.Second
		}
		scaleupT = time.NewTicker(interval)
		defer scaleupT.Stop()
	}
	// PR-C (issue #462): concurrent_requests target scale-up ticker.
	// Same 1 s cadence as scaleupTick. Nil opts out — no ticker, no
	// runTargets case.
	var targetsT *time.Ticker
	if l.targets != nil {
		interval := l.targets.Interval()
		if interval <= 0 {
			interval = api.ScaleUpDecisionIntervalSeconds * time.Second
		}
		targetsT = time.NewTicker(interval)
		defer targetsT.Stop()
	}
	// Floor reconciler ticker (issue #557 / ADR-071). 1 s cadence
	// mirrors scaleupTick / targetsTick; nil opts out. The trigger
	// supervises its own nil-safety (New(nil, ...) → Tick no-ops)
	// so a nil-safe wire here would also work, but a typed nil
	// ticker keeps the select arm dead as an explicit choice.
	var floorT *time.Ticker
	if l.floor != nil {
		interval := l.floor.Interval()
		if interval <= 0 {
			interval = api.FloorDecisionIntervalSeconds * time.Second
		}
		floorT = time.NewTicker(interval)
		defer floorT.Stop()
	}
	// Scheduled/predicted prewarm ticker. The durable intent table is the
	// source of truth, so a one-second safety cadence is safe across missed
	// notifications and schedd restarts. Nil opts out.
	var prewarmT *time.Ticker
	if l.prewarm != nil {
		interval := l.prewarm.Interval()
		if interval <= 0 {
			interval = time.Second
		}
		prewarmT = time.NewTicker(interval)
		defer prewarmT.Stop()
	}
	// Recent-load mirror ticker (issue #171). 1 s cadence keeps the
	// per-app RPS window current between reaper ticks (the reaper
	// itself runs at 10 s). nil mirror opts out — no ticker, no
	// runRecentLoad case, no aggressive block in runReaper.
	var recentLoadT *time.Ticker
	if l.recentLoad != nil {
		recentLoadT = time.NewTicker(time.Second)
		defer recentLoadT.Stop()
	}
	// Migrating-watchdog ticker (Tier A6 / ADR-067). 1 s cadence
	// parallel to the §6.1 watchdog — the watchdog is the only writer
	// that can move a row out of state='migrating' without a peer
	// commit, so its tick resolution is the operator's tripwire
	// latency for the new-owner vmmd dying mid-handoff. nil watchdog
	// opts out (the migratingWatchdogTick helper returns nil for a
	// nil ticker; the select case never fires).
	var migratingWatchdogT *time.Ticker
	if l.migratingWatchdog != nil {
		migratingWatchdogT = time.NewTicker(l.migratingWatchdog.interval)
		defer migratingWatchdogT.Stop()
	}
	// Dead-node reconciler ticker (stale-RUNNING billing-leak fix).
	// Default cadence api.DeadNodeReconcilerIntervalSeconds (30 s) —
	// see WithDeadNodeReconciler for why this is coarser than the
	// §6.1 watchdog's 1 s tick. nil opts out (the deadNodeTick
	// helper returns nil for a nil ticker; the select case never
	// fires).
	var deadNodeReconcilerT *time.Ticker
	if l.deadNodeReconciler != nil {
		deadNodeReconcilerT = time.NewTicker(l.deadNodeReconciler.interval)
		defer deadNodeReconcilerT.Stop()
	}
	// Instance divergence sweep ticker (ADR-191). Same nil-opts-out
	// shape as the dead-node reconciler above.
	var instanceDivergenceT *time.Ticker
	if l.instanceDivergence != nil {
		instanceDivergenceT = time.NewTicker(l.instanceDivergence.interval)
		defer instanceDivergenceT.Stop()
	}
	var adoptionReportsT *time.Ticker
	if l.adoptionReports != nil {
		adoptionReportsT = time.NewTicker(l.adoptionReports.interval)
		defer adoptionReportsT.Stop()
	}
	// Jobs dispatch + stuck-job reaper tickers (Mega-1, issue
	// #1184 Workstream A). Both gated on jobsDispatched so a
	// FAAS_JOBS_DISPATCH=0 cluster never ticks. 1s matches the
	// cron tick (PR-A pattern); 5s reaper keeps it cheap under
	// load (reaper is one SELECT + per-claim UPDATE).
	var jobsDispatchT *time.Ticker
	var jobsReaperT *time.Ticker
	if l.jobsDispatched {
		jobsDispatchT = time.NewTicker(time.Second)
		defer jobsDispatchT.Stop()
		jobsReaperT = time.NewTicker(5 * time.Second)
		defer jobsReaperT.Stop()
	}
	var workflowsDispatchT *time.Ticker
	if l.workflowsDispatched {
		workflowsDispatchT = time.NewTicker(time.Second)
		defer workflowsDispatchT.Stop()
	}
	// Workflow retention follows the same hourly cadence and deferred first
	// fire as the existing instance retention sweep. It is separately gated
	// because workflow retention is only attached when the workflow runtime is
	// configured, while the legacy instance retention path is always present.
	var workflowRetentionT *time.Ticker
	var workflowRetentionFirst <-chan time.Time
	if l.workflowRetention != nil {
		t := time.NewTicker(api.DefaultRetentionInterval)
		defer t.Stop()
		workflowRetentionT = t
		delay := time.NewTimer(retentionFirstFireDelay)
		defer delay.Stop()
		workflowRetentionFirst = delay.C
	}
	// Trigger dispatch ticker (issue #757 / ADR-100, commit #14).
	// 1 s cadence matches runCronTick and the §6.1 watchdog — a
	// trigger record sitting in `pending` for >1 tick before
	// dispatch is acceptable because broker pullers fill the
	// pending bucket from a side channel (commits #9-12). The
	// wakeup channel WakeupTriggers() drops into selects the
	// next-tick latency for batches that land mid-cycle.
	triggerT := time.NewTicker(time.Second)
	defer triggerT.Stop()
	// Event fanout has an advisory LISTEN wake and a durable outbox sweep.
	eventFanoutT := time.NewTicker(eventFanoutSafetyTick)
	defer eventFanoutT.Stop()
	l.dispatchEventFanoutSweep(ctx)
	serviceRecoveryT := time.NewTicker(time.Duration(api.ServiceRecoveryPollIntervalSeconds) * time.Second)
	defer serviceRecoveryT.Stop()
	l.dispatchServiceRecovery(ctx)
	serviceRolloutRecoveryT := time.NewTicker(time.Duration(api.ServiceRolloutRecoveryIntervalSeconds) * time.Second)
	defer serviceRolloutRecoveryT.Stop()
	primeRecoveryT := time.NewTicker(primeRecoveryInterval)
	defer primeRecoveryT.Stop()
	l.dispatchPrimeRecovery(ctx)
	workerRecoveryT := time.NewTicker(time.Duration(api.WorkerRecoveryPollIntervalSeconds) * time.Second)
	defer workerRecoveryT.Stop()
	l.dispatchWorkerRecovery(ctx)

	// Make sure the triggerWakeup channel exists before any
	// wakeup can race the first select iteration. WakeupTriggers
	// uses sync.Once internally too — this is the belt-and-braces
	// pre-create so a goroutine that calls WakeupTriggers from
	// the subscrib-er ring before run() reaches the select never
	// deadlocks on a nil channel.
	l.triggerWakeupOnce.Do(func() {
		l.triggerWakeup = make(chan struct{}, 1)
	})

	// ADR-190: register the main loop once every ticker exists, so a
	// beat gap is measured against the loop's real cadence. The 1 s
	// watchdog/trigger tickers guarantee an iteration at least once
	// a second when the goroutine is free; a missing beat means a
	// handler arm is blocking it.
	l.liveness.Register(MainLoopName, MainLoopBudget)

	for {
		l.beatMain()
		select {
		case <-ctx.Done():
			// Prime teardown uses a detached, bounded context. Join accepted
			// work before Run returns so its instance-state write can finish
			// while cmd/schedd still owns an open Postgres pool.
			if !l.workPool().drainFor(2*DestroyTimeout + 5*time.Second) {
				l.log.Warn("sched: timed out draining loop work during shutdown")
			}
			return nil
		case n, ok := <-notif:
			if !ok {
				// Defensive — wrapper guarantees open until ctx done.
				return nil
			}
			if n.Channel == db.NotifyAppWake || n.Channel == db.NotifyRuntimeConfigRestart {
				// Both boot VMs; the worker settles the durable row itself.
				l.dispatchExplicitWake(ctx, n)
				continue
			}
			if n.Channel == db.NotifyPrivateNetworkAttachmentChanged {
				if err := l.HandleDurableNotification(ctx, n); err != nil {
					l.log.Warn("sched: private network detach cleanup failed; leaving durable request pending", "err", err)
					continue
				}
			} else if n.Channel == db.NotifyPrivateNetworkChanged {
				if err := l.HandleDurableNotification(ctx, n); err != nil {
					l.log.Warn("sched: private network peering convergence failed; leaving durable request pending", "err", err)
					continue
				}
			} else {
				l.handleNotification(ctx, n)
			}
			if n.OutboxID != 0 {
				if err := db.AcknowledgeNotification(ctx, l.pool, n); err != nil && ctx.Err() == nil {
					l.log.Warn("sched: acknowledge durable notification", "id", n.OutboxID, "channel", n.Channel, "err", err)
				}
			}
		case <-reaperT.C:
			l.dispatchReaper(ctx)
		case <-reservationAuditT.C:
			l.submitWork(workReservationAudit, "tick", func() { l.engine.ReleaseStaleReservations(ctx) })
		case <-cronTicks:
			l.submitWork(workCronSweep, "sweep", func() { l.runCronTick(ctx) })
		case <-l.cronResume:
			l.submitWork(workCronSweep, "sweep", func() { l.runCronSweep(ctx) })
		case <-watchdogTick(watchdogT):
			l.dispatchWatchdog(ctx)
		case <-heartbeatTick(heartbeatT):
			l.submitWork(workHeartbeat, "tick", func() { l.runHeartbeat(ctx) })
		case <-diskDriftTick(diskDriftT):
			l.runDiskDrift(ctx)
		case <-instStatsTick(instStatsT):
			l.runInstanceStats(ctx)
		case <-scalingPolicyObservationTick:
			l.runScalingPolicyObservation(ctx)
		case <-scaleupTick(scaleupT):
			l.runScaleUp(ctx)
		case <-targetsTick(targetsT):
			l.submitWork(workTargets, "tick", func() { l.runTargets(ctx) })
		case <-floorTick(floorT):
			l.submitWork(workFloor, "tick", func() { l.runFloor(ctx) })
		case <-prewarmTick(prewarmT):
			l.submitWork(workPrewarm, "tick", func() { l.runPrewarm(ctx) })
		case <-recentLoadTick(recentLoadT):
			l.submitWork(workRecentLoad, "tick", func() { l.runRecentLoad(ctx) })
			l.submitWork(workSpare, "tick", func() { l.runSpareInstances(ctx) })
		case <-migratingWatchdogTick(migratingWatchdogT):
			l.runMigratingReconcile(ctx)
		case <-deadNodeTick(deadNodeReconcilerT):
			l.runDeadNodeReconcile(ctx)
		case <-deadNodeTick(instanceDivergenceT):
			l.runInstanceDivergence(ctx)
		case <-deadNodeTick(adoptionReportsT):
			l.submitWork(workAdoptionReport, "tick", func() { l.runAdoptionReports(ctx) })
		case <-jobsTick(jobsDispatchT):
			l.runJobsDispatchTick(ctx)
		case <-jobsTick(jobsReaperT):
			l.submitWork(workJobsReaper, "tick", func() { l.runJobsReaperTick(ctx) })
		case <-jobsTick(workflowsDispatchT):
			l.runWorkflowsDispatchTick(ctx)
		case <-workflowRetentionFirst:
			l.dispatchWorkflowRetention(ctx)
			workflowRetentionFirst = nil
		case <-workerRecoveryT.C:
			l.dispatchWorkerRecovery(ctx)
		case <-workflowRetentionTick(workflowRetentionT):
			l.dispatchWorkflowRetention(ctx)
		case <-retentionFirst:
			// One-shot first fire (see retentionFirstFireDelay). After
			// this the channel is set to nil so subsequent ticks
			// exclusively come from retentionT (the 1h ticker).
			l.dispatchRetention(ctx)
			retentionFirst = nil
		case <-retentionTick(retentionT):
			l.dispatchRetention(ctx)
		case <-invocationsRetentionTick(invocationsRetentionT):
			l.submitWork(workInvocationsRetention, "tick", func() { l.runInvocationsRetention(ctx) })
		case <-triggersRetentionTick(triggersRetentionT):
			l.submitWork(workTriggersRetention, "tick", func() { l.runTriggersRetention(ctx) })
		case <-fireNowT.C:
			// PR-D / issue #791: safety sweep. Picks up rows that
			// missed a NotifyCronRunNow delivery (Postgres bounce,
			// network blip). Same dispatcher as the notify arm —
			// drainPendingFireNowRequests is the single owner of the
			// claim + dispatch loop.
			l.submitWork(workCronFireNow, "drain", func() {
				l.failInterruptedFireNowRequests(ctx)
				l.drainPendingFireNowRequests(ctx)
			})
		case <-operatorIntentT.C:
			// PR #1099 P2 redesign: safety sweep. Picks up rows
			// that missed a NotifyOperatorIntent delivery
			// (Postgres bounce, network blip). Same dispatcher as
			// the notify arm — drainPendingOperatorIntents is the
			// single owner of the claim + dispatch loop. 30s
			// cadence (vs fire-now's 60s) matches the operator-
			// action SLA. The drain runs off the loop (ADR 20261104091530).
			l.dispatchOperatorIntents(ctx)
		case <-profileCaptureT.C:
			// ADR-1155 safety sweep: expiry plus queued rows whose
			// NotifyProfileCapture was lost.
			l.drainProfileCaptures(ctx)
		case <-operatorIntentCompletenessT.C:
			// PR-#TBD / C5: 60s observability sweep. Reads
			// events + operator_intents to drive
			// operatorActionTraceCompletenessRatio (gauge) and
			// operatorIntentOutcomeMissingTotal (counter). Both
			// queries are read-only; the body is nil-safe on
			// l.ops and tolerates a missing operator_intents
			// table (42P01) for fresh clusters pre-migration.
			l.runOperatorIntentCompletenessTick(ctx)
		case <-triggerT.C:
			l.dispatchRehearsalSweep(ctx)
			// Issue #757 / ADR-100: trigger dispatch tick. 1s
			// safety cadence; WakeupTriggers advances the
			// effective interval when a broker ack/nack wakes the
			// schedd mid-cycle (commits #16).
			l.dispatchTriggerTick(ctx)
		case <-eventFanoutT.C:
			l.dispatchEventFanoutSweep(ctx)
		case <-serviceRecoveryT.C:
			l.dispatchServiceRecovery(ctx)
		case <-serviceRolloutRecoveryT.C:
			l.runServiceRolloutRecovery(ctx)
		case <-primeRecoveryT.C:
			l.dispatchPrimeRecovery(ctx)
		case <-l.triggerWakeup:
			// Same arm as the 1s ticker. The wake channel is
			// buffered-size-1 so a burst of broker deliveries
			// coalesces to a single tick.
			l.dispatchTriggerTick(ctx)
		}
	}
}

// runServiceRolloutRecovery replays every durable zero-step rollout through
// the same bounded worker and per-app mutex used by notification-driven
// reconciliation. Submitting with the deployment id coalesces a concurrent
// deployment_changed delivery instead of running a duplicate handoff.
func (l *Loop) runServiceRolloutRecovery(ctx context.Context) {
	if l == nil || l.engine == nil || l.engine.store == nil {
		return
	}
	rollouts, err := l.engine.store.ListServiceRolloutsInFlight(ctx, l.engine.OwnerNodeID())
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			l.log.Warn("sched: list service rollouts for recovery", "err", err)
		}
		return
	}
	if len(rollouts) == 0 {
		l.serviceRolloutRecoveryCursor = 0
		return
	}
	start := l.serviceRolloutRecoveryCursor % len(rollouts)
	limit := workSpecs[workDeploymentReconcile].slots
	if limit > len(rollouts) {
		limit = len(rollouts)
	}
	for i := 0; i < limit; i++ {
		rollout := rollouts[(start+i)%len(rollouts)]
		deploymentID := rollout.ID
		l.submitWork(workDeploymentReconcile, deploymentID, func() {
			l.engine.ReconcileServiceDeployment(context.WithoutCancel(ctx), deploymentID)
		})
	}
	l.serviceRolloutRecoveryCursor = (start + limit) % len(rollouts)
}

// watchdogTick is a helper that turns a nil-ticker's channel into a
// never-firing channel. It keeps the main select above free of
// per-iteration nil checks.
func watchdogTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// retentionTick is the same nil-safe pattern as watchdogTick, kept
// separate so each ticker type's name shows up in stack traces if
// a future regression corrupts the channel wiring.
func retentionTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// workflowRetentionTick is the nil-safe channel adapter for the workflow
// retention ticker. A nil ticker disables the select arm entirely.
func workflowRetentionTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// invocationsRetentionTick mirrors retentionTick for the ADR-134
// PR-B invocations sweep.
func invocationsRetentionTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// triggersRetentionTick mirrors retentionTick for the ADR-134
// PR-E trigger_records sweep.
func triggersRetentionTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// heartbeatTick is the per-node liveness ticker (PR #114). Same
// nil-safe shape as the watchdog/retention tickers: nil ticker ⇒
// nil channel, so the select case never fires.
func heartbeatTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// diskDriftTick is the read-only /srv/fc/snap drift sweep ticker
// (PR scale-out readiness #3). Same nil-safe shape as
// heartbeatTick / retentionTick: nil ticker ⇒ nil channel, so the
// select case in Run never fires. Kept separate from
// heartbeatTick so each ticker type's name shows up in stack traces
// if a future regression corrupts the channel wiring.
func diskDriftTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// instStatsTick is the per-instance metrics ticker (issue #170 /
// PR-A). Same nil-safe shape as the heartbeat ticker: nil ticker
// ⇒ nil channel, so the select case never fires. Kept separate
// from heartbeatTick so each ticker type's name shows up in stack
// traces if a future regression corrupts the channel wiring.
func instStatsTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// scaleupTick is the reactive scale-up trigger ticker (issue #169 /
// #172). Same nil-safe shape as the heartbeat/retention tickers.
func scaleupTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// targetsTick (PR-C, issue #462) is the concurrent_requests target
// scale-up trigger ticker. Same nil-safe shape as scaleupTick.
func targetsTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// floorTick (issue #557 / ADR-071) is the proactive min-instances
// floor reconciler ticker. Same nil-safe shape as scaleupTick.
func floorTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

func prewarmTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// httpUnixBasePrefix is the synthesized URL prefix for
// gatewayd-internal when dialed over a unix socket. The dialer
// writes bytes directly to the socket, so the request line carries
// "http://<path>" — this constant is shared by DialGatewaySynth,
// DialGatewaySynthTarget, and HTTPClientForGatewaySynthTarget so
// goconst doesn't flag the string literal three times across the
// three sibling functions.
const httpUnixBasePrefix = "http://unix"

// httpScheme + httpsScheme are the URL schemes for the gatewayd-internal
// synth dial when the dial is TCP or DNS. httpScheme is the TLS-off
// fallback; httpsScheme is used when tlsCfg is non-nil. Two
// sibling functions (DialGatewaySynthTarget + HTTPClientForGatewaySynthTarget)
// each reference both — collapse into constants so goconst doesn't flag
// the literal three times across the package.
const (
	httpScheme  = "http"
	httpsScheme = "https"
)

// MaxParksPerTickPerApp bounds the aggressive-reaper (issue #171)
// per-app per-tick park count. Without a cap, a single tick could
// block the reaper for `N × ~150 ms` ≈ 7.5 s on a 50-instance
// burst that just dropped to zero RPS. 8 keeps the per-tick impact
// at ~1.2 s — within schedd's 1 Hz watchdog tick budget and well
// under the reaper's 10 s tick.
const MaxParksPerTickPerApp = 8

// recentLoadTick is the aggressive-reaper signal-mirror ticker
// (issue #171). Same nil-safe shape as scaleupTick — nil ticker ⇒
// nil channel, so the select case never fires. Production wires
// this at 1 s so the rolling window stays current between reaper
// ticks (the reaper itself runs at 10 s).
func recentLoadTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// migratingWatchdogTick is the Tier A6 / ADR-067 wedged-migration
// self-healer ticker. Same nil-safe shape as recentLoadTick —
// nil ticker nil channel, so the select case in Run never
// fires. Kept separate from recentLoadTick so each ticker type's
// name shows up in stack traces if a future regression corrupts
// the channel wiring.
func migratingWatchdogTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// deadNodeTick is the stale-RUNNING billing-leak reconciler ticker.
// Same nil-safe shape as migratingWatchdogTick — nil ticker nil
// channel, so the select case in Run never fires. Kept separate so a
// regression that corrupts channel wiring shows up against a
// recognisable name in the stack trace instead of a generic
// "ticker returned nil" panic.
func deadNodeTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// jobsTick gates the Mega-1 dispatch + reaper tickers on a nil
// pointer (jobsDispatched=false), so the select arms never fire
// when FAAS_JOBS_DISPATCH=0. Mirrors deadNodeTick so the wired-
// but-off invariant is indistinguishable from off-by-default.
func jobsTick(t *time.Ticker) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}

// runHeartbeat dispatches one sweep of the per-node liveness
// ticker. Exported as a method so tests can drive a single tick
// without spinning up Run's goroutine. Tick errors are logged
// inside Heartbeat.Tick — Run never returns them so a transient
// DB blip can't tear down the loop.
func (l *Loop) runHeartbeat(ctx context.Context) {
	if err := l.heartbeat.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("heartbeat tick error", "err", err)
	}
	// Recovery must be driven from here, not only from Heartbeat.Run:
	// this loop is what production actually runs, and Run is reserved
	// for standalone/test drivers. Wiring TickRecover only into Run
	// left node recovery as dead code on the real path — verified
	// against a live fleet, where a frozen-then-resumed vmmd stayed
	// inactive for six minutes with the fix supposedly deployed.
	l.heartbeat.TickRecover(ctx)
}

// runDiskDrift dispatches one sweep of the read-only /srv/fc/snap
// vs DB drift sweep (PR scale-out readiness #3). Exported as a
// method so tests drive a single tick without spinning up Run's
// goroutine. Tick errors are logged + swallowed (the sweep is
// diagnostic — Tick never returns an error today, but if a future
// contributor adds one we still want the loop to keep ticking).
// Drift counts are logged inside DiskDrift.Tick; this dispatch
// helper intentionally has no return path for them.
//
// The ctx passed in is wrapped with the per-tick timeout
// (sched.DefaultDiskDriftTickTimeout = 5s) so a slow /srv/fc/snap
// ReadDir cannot freeze the loop's 1 Hz tick budget. The
// direct-call test surface (TestLoopRunDiskDriftDispatchesTick)
// passes a context that already has its own deadline — the
// WithTimeout wrap is composable.
func (l *Loop) runDiskDrift(ctx context.Context) {
	if l.diskDrift == nil {
		// Direct-call guard for tests; the select case is already
		// gated by the nil-ticker pattern in diskDriftTick (a nil
		// ticker returns a nil channel, so the case never fires).
		return
	}
	tickCtx, cancel := context.WithTimeout(ctx, l.diskDrift.timeout)
	defer cancel()
	if _, err := l.diskDrift.Tick(tickCtx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("disk-drift tick error", "err", err)
	}
}

// runInstanceStats dispatches one sweep of the per-instance
// metrics poller (issue #170 / PR-A). Same shape as runHeartbeat
// — exported as a method so tests drive a single tick without
// spinning up Run's goroutine. Tick errors are logged + swallowed
// (a partial sweep is still useful; the next tick has a fresh
// chance). The nil guard mirrors runHeartbeat's defensiveness
// even though Run's ticker construction gates instStatsT to nil
// when the poller is absent — keeping the helper panic-safe
// means tests can call it directly on a bare Loop without
// tripping an unhelpful nil pointer dereference.
func (l *Loop) runInstanceStats(ctx context.Context) {
	if l.instStats == nil {
		return
	}
	if err := l.instStats.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("instance stats tick error", "err", err)
	}
}

// runWatchdog dispatches one sweep of the §6.1 watchdog. Exported as a
// method so tests can drive a single tick without spinning up Run's
// goroutine.
func (l *Loop) runWatchdog(ctx context.Context) {
	l.watchdog.sweepRuns(ctx)
}

// dispatchWatchdog runs the sweep on the work pool: a stuck row's destroy
// can wait 5 s, and a partitioned node's rows retry every tick
// (ADR-20261028200212). The same tick watches the capacity streams this
// scheduler receives (ADR-20261029085904) and the CPU pressure of the nodes
// whose readings it receives (ADR 20261030100950).
func (l *Loop) dispatchWatchdog(ctx context.Context) {
	l.submitWork(workWatchdog, "tick", func() {
		l.runWatchdog(ctx)
		if l.engine != nil {
			now := time.Now()
			l.engine.ObserveCapacityStreams(ctx, now)
			l.engine.ObserveCPUPressure(ctx, now)
		}
	})
}

// runRetention dispatches one sweep of the §17 retention sweep. Same
// shape as runWatchdog — exported as a method so tests drive a single
// tick without spinning up Run. Errors from SweepOnce are logged +
// swallowed (the sweep itself is idempotent + redelivery-safe; an
// error means a transient store outage, not a permanent fault).
func (l *Loop) runRetention(ctx context.Context) {
	if l.retention == nil {
		return
	}
	deleted, err := l.retention.SweepOnce(ctx)
	if err != nil {
		l.log.Warn("retention: sweep failed", "err", err)
		return
	}
	if deleted > 0 {
		l.log.Info("retention: swept", "deleted", deleted)
	}
}

// runDeadLetterRetention dispatches one unified Failed Events projection
// retention sweep. Errors are logged and retried on the next hourly tick.
// forgetDepartedApps deletes the metric series of every app that was in the
// previous reaper tick's owned list and is not in apps: deleted, or now owned
// by another scheduler (ADR 20261103131546). Series an app still emits come
// back on its next observation.
func (l *Loop) forgetDepartedApps(apps []state.App) {
	if l.ops == nil {
		return
	}
	current := make(map[string]struct{}, len(apps))
	for _, app := range apps {
		current[app.ID] = struct{}{}
	}
	l.ownedAppsMu.Lock()
	previous := l.ownedApps
	l.ownedApps = current
	l.ownedAppsMu.Unlock()
	for id := range previous {
		if _, ok := current[id]; !ok {
			l.ops.ForgetApp(id)
		}
	}
}

// dispatchAppPark parks every live instance of appID on the work pool (ADR
// 20261103164725). ParkApp snapshots or destroys each instance and checks
// again under the app lock that the app must still park, so a duplicate or
// late submit is harmless. A dropped submit is retried by the next reaper
// tick, which re-reads the app and account status.
func (l *Loop) dispatchAppPark(ctx context.Context, appID, reason string) {
	l.submitWork(workAppPark, appID, func() {
		if acted, err := l.engine.ParkApp(ctx, appID); err != nil {
			l.log.Warn("sched: park app failed", "app", appID, "reason", reason, "acted", acted, "err", err)
		} else if acted > 0 {
			l.log.Info("sched: parked app reconciled", "app", appID, "reason", reason, "instances", acted)
		}
	})
}

// dispatchRetention runs the hourly instance, dead-letter and cron-history
// retention off the loop (ADR 20261103131546). They delete in repeated
// batches; inline, a large backlog held the stats tick, cron and the
// triggers behind them.
func (l *Loop) dispatchRetention(ctx context.Context) {
	l.submitWork(workRetention, "tick", func() {
		l.runRetention(ctx)
		l.runDeadLetterRetention(ctx)
		l.runCronHistoryRetention(ctx)
		l.runCronPrewakeRetention(ctx)
	})
}

func (l *Loop) runDeadLetterRetention(ctx context.Context) {
	if l.deadLetterRetention == nil {
		return
	}
	deleted, err := l.deadLetterRetention.SweepOnce(ctx)
	if err != nil {
		l.log.Warn("dead-letter retention: sweep failed", "err", err)
		return
	}
	if deleted > 0 {
		l.log.Info("dead-letter retention: swept", "deleted", deleted)
	}
}

// runInvocationsRetention dispatches one tick of the ADR-134 PR-B
// invocations sweep (retention + deadline breach). Mirrors
// runRetention's shape: tick errors are logged + swallowed (the
// sweep is idempotent and a transient DB blip retries next tick).
func (l *Loop) runInvocationsRetention(ctx context.Context) {
	if l.invocationsRetention == nil {
		return
	}
	retentionDeleted, deadlineForced, err := l.invocationsRetention.SweepOnce(ctx)
	if err != nil {
		l.log.Warn("invocations retention: sweep failed", "err", err)
		return
	}
	if retentionDeleted > 0 || deadlineForced > 0 {
		l.log.Info("invocations retention: swept",
			"deleted", retentionDeleted,
			"deadline_forced", deadlineForced)
	}
}

// runTriggersRetention dispatches one tick of the ADR-134 PR-E
// trigger_records sweep. Same shape as runInvocationsRetention.
func (l *Loop) runTriggersRetention(ctx context.Context) {
	if l.triggersRetention == nil {
		return
	}
	deleted, err := l.triggersRetention.SweepOnce(ctx, api.TriggerRetentionBatchMax)
	if err != nil {
		l.log.Warn("trigger_records retention: sweep failed", "err", err)
		return
	}
	if deleted > 0 {
		l.log.Info("trigger_records retention: swept", "deleted", deleted)
	}
}

// runMigratingReconcile dispatches one sweep of the Tier A6 /
// ADR-067 migrating-instance watchdog. Same shape as
// runRetention — exported as a method so tests drive a single
// tick without spinning up Run. Tick errors are logged +
// swallowed (the inner Engine.ReconcileExpiredMigrations is
// per-row recoverable; a transient DB blip on the input
// ListExpiredMigrations query is the only error that surfaces
// here, and the next tick retries).
//
// context.Canceled is treated as a normal shutdown signal
// (matches migrating_watchdog.go's own ctx-cancel handling);
// we don't surface it as a Warn, since the schedd is about to
// exit and operators don't need a flurry of "tick failed" logs
// at shutdown.
func (l *Loop) runMigratingReconcile(ctx context.Context) {
	if l.migratingWatchdog == nil {
		// Direct-call guard for tests; the select case is already
		// gated by the nil-ticker pattern in migratingWatchdogTick
		// (a nil ticker returns a nil channel, so the case never
		// fires).
		return
	}
	reconciled, err := l.migratingWatchdog.handle(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			l.log.Warn("migrating watchdog: tick failed", "err", err)
		}
		return
	}
	if reconciled > 0 {
		l.log.Debug("migrating watchdog: tick reconciled", "reconciled", reconciled)
	}
}

// runDeadNodeReconcile dispatches one sweep of the stale-RUNNING
// billing-leak reconciler. Exported as a method so tests drive a
// single tick without spinning up Run. Per-batch errors are logged
// + swallowed: a transient DB blip on the ListRunningInstancesOnDeadNodes
// query is the only error that surfaces here, and the next tick
// retries. Per-row outcomes (failed / conflict / error) are reported
// by the metric inside Engine.ReconcileDeadNodeInstances — this
// dispatch helper intentionally has no return path for them.
//
// context.Canceled is treated as a normal shutdown signal (matches
// runMigratingReconcile); we don't surface it as a Warn since the
// schedd is about to exit and operators don't need a flurry of
// "tick failed" logs at shutdown.
func (l *Loop) runDeadNodeReconcile(ctx context.Context) {
	if l.deadNodeReconciler == nil {
		// Direct-call guard for tests; the select case is already
		// gated by the nil-ticker pattern in deadNodeTick (a nil
		// ticker returns a nil channel, so the case never fires).
		return
	}
	reconciled, err := l.deadNodeReconciler.handle(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			l.log.Warn("dead-node reconciler: tick failed", "err", err)
		}
		return
	}
	// No per-tick log on reconciled>0 here — the reconciler itself
	// logs at Warn when any orphaned instances were terminated, and
	// the metric carries the per-row outcome. A second Debug log at
	// this layer would be noise.
	_ = reconciled
}

// runInstanceDivergence dispatches one ADR-191 sweep. Same dispatch
// shape and same swallow-on-cancel rule as runDeadNodeReconcile above;
// per-row outcomes live on the instance_divergence_total metric.
func (l *Loop) runInstanceDivergence(ctx context.Context) {
	if l.instanceDivergence == nil {
		return
	}
	if _, err := l.instanceDivergence.handle(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("instance divergence: tick failed", "err", err)
	}
}

// runAdoptionReports applies any new adoption report. Same swallow-on-cancel
// rule as runInstanceDivergence.
func (l *Loop) runAdoptionReports(ctx context.Context) {
	if l.adoptionReports == nil {
		return
	}
	if _, err := l.adoptionReports.handle(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("adoption reports: tick failed", "err", err)
	}
}

func (l *Loop) hasScalingPolicyObservationStore() bool {
	if l == nil || l.engine == nil {
		return false
	}
	_, ok := l.engine.Store().(state.AppScalingPolicyConvergenceStore)
	return ok
}

// runScalingPolicyObservation records the revisions in the app rows this
// schedd can own. Scaling controllers continue to make decisions on their
// existing cadence; this watermark reports that the scheduler has loaded the
// runtime policy, not that a metric-driven replica target has been attained.
func (l *Loop) runScalingPolicyObservation(ctx context.Context) {
	if l == nil || l.engine == nil {
		return
	}
	store := l.engine.Store()
	observer, ok := store.(state.AppScalingPolicyConvergenceStore)
	if !ok {
		return
	}
	ownerNodeID := l.engine.OwnerNodeID()
	var apps []state.App
	var err error
	if lists := l.appLists(store); ownerNodeID != "" {
		apps, err = lists.ListAppsByNodeID(ctx, ownerNodeID)
	} else {
		apps, err = lists.ListAllApps(ctx)
	}
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			l.log.Warn("scaling policy observation: list apps", "err", err)
		}
		return
	}
	// ADR 20261103094355: one statement for the pass, rewriting only the
	// rows that changed or are due a refresh. One statement per app ran on
	// this loop and held the one-second triggers for a round trip per app.
	if batch, ok := store.(state.AppScalingPolicyObservationBatchStore); ok {
		observations := make([]state.AppScalingPolicyObservation, 0, len(apps))
		for _, app := range apps {
			if app.ScalingPolicyRevision > 0 && l.engine.ownsAppDecision(app) {
				observations = append(observations, state.AppScalingPolicyObservation{AppID: app.ID, Revision: app.ScalingPolicyRevision})
			}
		}
		if _, err := batch.RecordAppScalingPolicyObservations(ctx, ownerNodeID, observations); err != nil && !errors.Is(err, context.Canceled) {
			l.log.Warn("scaling policy observation: record apps", "apps", len(observations), "err", err)
		}
		return
	}
	for _, app := range apps {
		if app.ScalingPolicyRevision <= 0 || !l.engine.ownsAppDecision(app) {
			continue
		}
		if err := observer.RecordAppScalingPolicyObserved(ctx, app.ID, ownerNodeID, app.ScalingPolicyRevision); err != nil && !errors.Is(err, context.Canceled) {
			l.log.Warn("scaling policy observation: record app", "app", app.ID, "revision", app.ScalingPolicyRevision, "err", err)
		}
	}
}

func (l *Loop) observeAppScalingPolicy(ctx context.Context, appID string) {
	if l == nil || l.engine == nil {
		return
	}
	observer, ok := l.engine.Store().(state.AppScalingPolicyConvergenceStore)
	if !ok {
		return
	}
	app, err := l.engine.Store().AppByID(ctx, appID)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			l.log.Warn("scaling policy observation: load app", "app", appID, "err", err)
		}
		return
	}
	if app.ScalingPolicyRevision <= 0 {
		return
	}
	// Every schedd hears app_changed, but only the owner may acknowledge
	// the revision; the others warned on every change (H5-17).
	owner := l.engine.OwnerNodeID()
	if owner != "" && app.NodeID != owner {
		return
	}
	if err := observer.RecordAppScalingPolicyObserved(ctx, app.ID, owner, app.ScalingPolicyRevision); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("scaling policy observation: record changed app", "app", app.ID, "revision", app.ScalingPolicyRevision, "err", err)
	}
}

// runScaleUp dispatches one tick of the per-app reactive scale-up
// trigger (issue #169 / #172). The tick runs asynchronously because
// its optional Prometheus scrape can otherwise hold the scheduler loop
// for the HTTP client's timeout. At most one tick is in flight; a slow
// scrape therefore causes the next cadence to be skipped rather than
// creating concurrent ring-buffer writers or piling up goroutines.
func (l *Loop) runScaleUp(ctx context.Context) {
	if l == nil || l.scaleup == nil {
		return
	}
	l.scaleupMu.Lock()
	if l.scaleupRunning {
		l.scaleupMu.Unlock()
		return
	}
	l.scaleupRunning = true
	trigger := l.scaleup
	l.scaleupMu.Unlock()
	go func() {
		defer func() {
			l.scaleupMu.Lock()
			l.scaleupRunning = false
			l.scaleupMu.Unlock()
		}()
		if err := trigger.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) && l.log != nil {
			l.log.Warn("scaleup tick error", "err", err)
		}
	}()
}

// runTargets (PR-C, issue #462) dispatches one tick of the
// concurrent_requests target scale-up trigger. Mirror of runScaleUp
// — Tick errors are logged, never returned, so a transient store
// blip can't tear down the loop. Nil-safe via the
// InstatsReader.MaxInflightForApp contract inside Tick itself.
func (l *Loop) runTargets(ctx context.Context) {
	if err := l.targets.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("targets tick error", "err", err)
	}
}

// runFloor (issue #557 / ADR-071) dispatches one tick of the
// proactive min-instances floor reconciler. Same shape as
// runTargets — Tick errors are logged, never returned, so a
// transient store outage can't tear down the loop. The trigger
// itself is nil-safe (Tick on a nil *Trigger is a no-op); the
// nil-check here is defence-in-depth for the typed-nil ticker arm.
func (l *Loop) runFloor(ctx context.Context) {
	if l.floor == nil {
		return
	}
	if err := l.floor.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("floor tick error", "err", err)
	}
}

func (l *Loop) runPrewarm(ctx context.Context) {
	if l.prewarm == nil {
		return
	}
	if err := l.prewarm.Tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
		l.log.Warn("prewarm tick error", "err", err)
	}
}

// runRecentLoad dispatches one tick of the aggressive-reaper signal
// mirror (issue #171). Same shape as runScaleUp — Touch errors are
// swallowed (the mirror keeps its previous ring; the reaper sees
// stale-but-non-zero, the safer direction). Exported as a method
// so tests drive a single tick without spinning up Run.
//
// Note: we use `time.Now()` here (not `l.now()`) because the
// 1 s mirror cadence is wall-clock driven — the reaper's decision
// tick is the only place that hooks the fake clock for test
// determinism (runReaper → l.now() at loop.go:593). The mirror's
// own behaviour under a frozen clock is exercised by the
// per-tick integration tests (TestLoopReaperAggressive*) which
// drive Touch directly with the frozen value.
func (l *Loop) runRecentLoad(ctx context.Context) {
	if l.recentLoad == nil {
		return
	}
	l.recentLoad.Touch(ctx, time.Now())
}

// maxConcurrentPrimes bounds dispatchPrime's off-loop workers. Prime
// takes a per-app lock (Engine.Prime → lockApp), so concurrent primes
// for one app serialize anyway; this bounds the fan-out across apps and
// keeps goroutine growth from a notify burst bounded.
const maxConcurrentPrimes = api.SnapshotPrimeConcurrentSlots

const maxSnapshotPrimeAttempts = 2

// finalPrimeAttemptKey marks the context of dispatchPrime's last attempt, so a
// transient capture failure there activates the release without a snapshot
// instead of failing it (prod hunt r71).
type finalPrimeAttemptKey struct{}

func withFinalPrimeAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, finalPrimeAttemptKey{}, true)
}

func finalPrimeAttempt(ctx context.Context) bool {
	final, _ := ctx.Value(finalPrimeAttemptKey{}).(bool)
	return final
}

// maxPrimeRuntimeValuesRetries bounds how often a prime boots again because
// the app's config or secrets changed while it booted.
const maxPrimeRuntimeValuesRetries = 3

func snapshotPrimeInterruptedByShutdown(ctx context.Context, err error) bool {
	if ctx == nil || err == nil {
		return false
	}
	switch ctx.Err() {
	case context.Canceled:
		return errors.Is(err, context.Canceled) || status.Code(err) == codes.Canceled
	case context.DeadlineExceeded:
		return errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded
	default:
		return false
	}
}

func retryableSnapshotPrimeError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	switch status.Code(err) {
	case codes.DeadlineExceeded, codes.Unavailable:
		return true
	default:
		return false
	}
}

// workPool returns the loop's bounded off-loop task pool, building it on
// first use (ADR-191). Lazy because tests construct a Loop and call
// handleNotification directly without ever entering Run.
func (l *Loop) workPool() *workPool {
	l.workOnce.Do(func() {
		if l.work == nil {
			l.work = newWorkPool(l.log, l.ops)
		}
	})
	return l.work
}

// submitWork hands one task to the pool. Thin wrapper so every call site
// reads the same and the nil-Loop case stays impossible.
func (l *Loop) submitWork(kind workKind, key string, fn func()) string {
	return l.workPool().submit(kind, key, fn)
}

// dispatchPrime runs Engine.Prime off the loop's select goroutine.
//
// Prime does real VM work — cold boot then snapshot — so it can occupy
// the goroutine for tens of seconds. That goroutine is shared: Loop.run
// selects over the pg_notify channel AND the reaper, cron and watchdog
// tickers. A slow Prime therefore stops the reaper, cron and watchdog
// too, and a Prime that never returns stops them forever.
//
// That is not hypothetical. On 2026-09-03 a PauseAndSnapshot with no
// deadline blocked in grpc waitOnHeader for 10+ minutes; schedd stayed
// `active`, answered /metrics in 30ms, and did no work at all. The
// SIGQUIT dump showed one goroutine in
// handleNotification → Prime → snapshotAndPark → PauseAndSnapshot and
// ZERO goroutines blocked on a mutex — the stall was head-of-line
// blocking on this select, not lock contention.
//
// SnapshotTimeout now bounds that RPC, so the block is finite; running
// off-loop additionally keeps a merely-slow prime from delaying the
// reaper and watchdog behind it.
//
// When every slot is busy the call runs INLINE rather than being
// dropped. A dropped snapshot_prime strands the deployment in
// `snapshotting` with nothing to retry it (the notification is
// consumed and gone), which is exactly the state this bug left
// deployments in. Blocking the loop is the lesser harm, and it is
// bounded by SnapshotTimeout + the cold-boot budget.
// Durable replay can race a still-running LISTEN delivery, so a deployment
// already in flight is coalesced before it consumes another prime slot.
func (l *Loop) dispatchPrime(ctx context.Context, appID, deploymentID string) string {
	return l.submitWork(workPrime, appID+"\x00"+deploymentID, func() {
		ctx, err := l.engine.prepareDeploymentVolumes(ctx, appID, deploymentID, volumeNodesReadyWait)
		if err != nil {
			if l.engine.primeAwaitsVolumes(ctx, deploymentID, err) {
				l.awaitDeploymentVolumes(ctx, appID, deploymentID)
				return
			}
			l.finishFailedPrime(ctx, appID, deploymentID, 0, err)
			return
		}
		attempts, valuesChanged := 0, 0
		for attempt := 1; attempt <= maxSnapshotPrimeAttempts; attempt++ {
			attempts++
			primeCtx := ctx
			if attempt == maxSnapshotPrimeAttempts {
				primeCtx = withFinalPrimeAttempt(ctx)
			}
			err = l.engine.Prime(primeCtx, appID, deploymentID)
			if err == nil || errors.Is(err, state.ErrSnapshotPrimeStale) {
				return
			}
			if errors.Is(err, errPrimeActivationPending) {
				l.log.Warn("sched: prime activation handoff pending; recovery will retry", "app", appID, "deployment", deploymentID, "err", err)
				return
			}
			// A config or secret change while the prime booted (env set,
			// a rotation, CI setting secrets right after deploy) is not
			// the release's fault: boot it again with the new values. It
			// has its own budget so a timeout retry is not spent on it
			// (deploy-path review P3).
			if errors.Is(err, state.ErrRuntimeValuesChanged) && valuesChanged < maxPrimeRuntimeValuesRetries && ctx.Err() == nil {
				valuesChanged++
				attempt--
				l.log.Warn("sched: app config or secrets changed during snapshot prime; priming again",
					"app", appID, "deployment", deploymentID, "retry", valuesChanged, "err", err)
				continue
			}
			if attempt == maxSnapshotPrimeAttempts || !retryableSnapshotPrimeError(err) || ctx.Err() != nil {
				break
			}
			l.log.Warn("sched: transient snapshot prime failure; retrying",
				"app", appID, "deployment", deploymentID, "attempt", attempt, "err", err)
		}
		if err != nil {
			l.finishFailedPrime(ctx, appID, deploymentID, attempts, err)
		}
	})
}

// finishFailedPrime decides what a prime that failed after its retries does
// to the deployment: a shutdown, or a node-capacity or financial compute
// authority refusal inside api.SnapshotPrimeCapacityMaxWait, leaves it
// snapshotting for prime recovery; anything else fails it.
func (l *Loop) finishFailedPrime(ctx context.Context, appID, deploymentID string, attempts int, err error) {
	if snapshotPrimeInterruptedByShutdown(ctx, err) {
		l.log.Info("sched: snapshot prime interrupted by daemon shutdown; leaving deployment recoverable",
			"app", appID, "deployment", deploymentID, "err", err)
		return
	}
	if l.engine.primeAwaitsCapacity(ctx, deploymentID, err) {
		l.log.Info("sched: snapshot prime refused for node capacity or compute authority; prime recovery will retry",
			"app", appID, "deployment", deploymentID, "max_wait", api.SnapshotPrimeCapacityMaxWait, "err", err)
		return
	}
	if l.engine.primeAwaitsVolumes(ctx, deploymentID, err) {
		l.log.Info("sched: deployment's volumes are still being copied; prime recovery will retry",
			"app", appID, "deployment", deploymentID, "max_wait", api.AppVolumePrepareMaxWait)
		return
	}
	l.log.Warn("sched: prime failed", "app", appID, "deployment", deploymentID, "attempts", attempts, "err", err)
	l.engine.markPrimeFailed(ctx, deploymentID, err)
}

// waitPrimes blocks until every task dispatched off the loop has
// returned.
//
// Tests need this because the work pool moves handler bodies off the
// caller's goroutine: a test that calls handleNotification and asserts on
// the resulting rows would otherwise race the worker. Production has no
// caller — the loop is never "done".
//
// Named for its original prime-only scope; it now drains every kind.
func (l *Loop) waitPrimes() {
	l.workPool().drain()
}

// HandleNotification exposes the existing notification dispatcher to the
// durable replay worker. The normal LISTEN loop and replay path share the same
// idempotent handler so a missed wakeup cannot create a second policy surface.
func (l *Loop) HandleNotification(ctx context.Context, n db.Notification) {
	l.handleNotification(ctx, n)
}

// HandleDurableNotification reports whether the work completed so the outbox
// can retry transient wake failures instead of acknowledging a lost prewarm.
func (l *Loop) HandleDurableNotification(ctx context.Context, n db.Notification) error {
	if n.Channel == db.NotifyAppWake {
		return l.handleAppWake(ctx, n)
	}
	if n.Channel == db.NotifyRuntimeConfigRestart {
		return l.handleRuntimeConfigRestart(ctx, n)
	}
	if n.Channel == db.NotifyPrivateNetworkAttachmentChanged {
		if l.privateNetwork == nil {
			return nil
		}
		return l.privateNetwork.Handle(ctx, n)
	}
	if n.Channel == db.NotifyPrivateNetworkChanged {
		if l.privateNetworkDelete != nil {
			if err := l.privateNetworkDelete.Handle(ctx, n); err != nil {
				return err
			}
		}
		if l.privateNetworkPolicy != nil {
			if err := l.privateNetworkPolicy.Handle(ctx, n); err != nil {
				return err
			}
		}
		if l.privateNetworkPeering == nil {
			return nil
		}
		return l.privateNetworkPeering.Handle(ctx, n)
	}
	l.handleNotification(ctx, n)
	return nil
}

func (l *Loop) handleRuntimeConfigRestart(ctx context.Context, n db.Notification) error {
	var payload struct {
		AppID    string                                   `json:"app_id"`
		WakeID   string                                   `json:"wake_id"`
		Scope    string                                   `json:"scope"`
		Standard *state.ApplicationStandardRuntimeRefresh `json:"application_standard"`
	}
	if err := json.Unmarshal([]byte(n.Payload), &payload); err != nil {
		return fmt.Errorf("sched: decode runtime config restart payload: %w", err)
	}
	if payload.AppID == "" || payload.WakeID == "" {
		return errors.New("sched: runtime config restart payload requires app_id and wake_id")
	}
	var out CoordOutcome
	var err error
	if payload.Standard != nil {
		out, err = l.engine.RefreshApplicationStandard(ctx, state.ApplicationStandardRuntimeRefreshRequest{AppID: payload.AppID, WakeID: payload.WakeID, Standard: *payload.Standard})
		if errors.Is(err, state.ErrApplicationStandardRefreshDeferred) {
			err = errors.Join(db.ErrNotificationDeferred, err)
		}
	} else if payload.Scope != "" {
		out, err = l.engine.RefreshRuntimeConfigForEnvironment(ctx, payload.AppID, payload.WakeID, payload.Scope)
	} else {
		out, err = l.engine.RefreshRuntimeConfig(ctx, payload.AppID, payload.WakeID)
	}
	if err != nil {
		return fmt.Errorf("sched: runtime config restart %s: %w", payload.WakeID, err)
	}
	if out.Instance != nil {
		l.log.Info("sched: runtime configuration applied", "app", payload.AppID,
			"wake_id", out.Instance.WakeID, "instance", out.Instance.InstanceID)
	}
	return nil
}

func (l *Loop) handleAppWake(ctx context.Context, n db.Notification) error {
	var p struct {
		AppID  string `json:"app_id"`
		WakeID string `json:"wake_id"`
		// InstanceID names the frozen VM apid expects this wake to resume
		// (#6639). It is a thaw preference only, like a session hint.
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
		return fmt.Errorf("sched: decode app_wake payload: %w", err)
	}
	if p.AppID == "" || p.WakeID == "" {
		return errors.New("sched: app_wake payload requires app_id and wake_id")
	}
	wakeCtx := withRequestedWakeID(context.WithoutCancel(ctx), p.WakeID)
	wakeCtx = WithPreferredInstance(wakeCtx, p.InstanceID)
	if handled, err := l.engine.WakeWorkerApp(wakeCtx, p.AppID); handled {
		if err != nil {
			return fmt.Errorf("sched: explicit app wake %s: %w", p.WakeID, err)
		}
		l.log.Info("sched: explicit worker app wake reconciled", "app", p.AppID, "wake_id", p.WakeID)
		return nil
	}
	out, err := l.engine.EnsureWake(wakeCtx, p.AppID, TriggerAppWake)
	if err != nil {
		return fmt.Errorf("sched: explicit app wake %s: %w", p.WakeID, err)
	}
	if out.Instance != nil {
		l.log.Info("sched: explicit app wake completed", "app", p.AppID, "wake_id", out.Instance.WakeID, "instance", out.Instance.InstanceID)
		l.engine.noteWakeServedByInstance(wakeCtx, p.AppID, p.WakeID, out.Instance)
	}
	return nil
}

// handleNotification decodes the JSON payload and applies the policy.
//
//   - app_changed: `kind=parked` tears down the app's live instances and
//     `kind=restart` parks, snapshots, and queues one fresh wake; lifecycle
//     changes reconcile service replicas. Other app changes are informational.
//     Wake materialises request-mode instances on demand (first request), so
//     no eager instance creation is needed there.
//   - deployment_changed: a deployment becoming live reconciles its service
//     replica target; other transitions remain informational.
//   - snapshot_prime: imaged finished building a deployment's layer; boot it
//     once, snapshot it, and park it (spec §5 step 6, ADR-018).
//   - layer_published: imaged stored and replicated a deployment's layer;
//     verify it now so its prime does not (ADR-038 amendment 2026-11-17).
func (l *Loop) handleNotification(ctx context.Context, n db.Notification) {
	switch n.Channel {
	case db.NotifyAppWake:
		if err := l.handleAppWake(ctx, n); err != nil {
			if errors.Is(err, ErrAppOwnedByAnotherNode) {
				l.log.Debug("sched: explicit app wake left to the owning node", "err", err)
				return
			}
			l.log.Warn("sched: explicit app wake failed", "err", err)
		}
	case db.NotifyAppChanged:
		p, err := db.ParseAppChangedPayload(n.Payload)
		if err != nil {
			l.ops.ObserveNotificationPayloadRejected(db.NotifyAppChanged, "main")
			l.log.Warn("sched: bad app_changed payload", "err", err)
			return
		}
		if p.Kind == "parked" || p.Kind == "account_suspended" {
			if p.AppID == "" {
				l.log.Warn("sched: park lifecycle notification missing app_id", "kind", p.Kind)
				return
			}
			// ADR 20261103164725: parking snapshots or destroys every live
			// instance; it runs on the work pool, not this select loop.
			l.dispatchAppPark(ctx, p.AppID, p.Kind)
			return
		}
		if p.Kind == "restart" {
			if p.AppID == "" {
				l.log.Warn("sched: restart app notification missing app_id")
				return
			}
			// Restart can include a snapshot capture and a cold boot. Keep
			// the notification loop responsive while the engine's restart
			// single-flight coalesces duplicate requests for this app.
			appID, wakeID := p.AppID, p.WakeID
			l.submitWork(workRestart, appID, func() {
				out, err := l.engine.RestartApp(context.WithoutCancel(ctx), appID, wakeID)
				if err != nil {
					l.log.Warn("sched: restart app failed", "app", appID, "err", err)
					return
				}
				if out.Instance != nil {
					l.log.Info("sched: app restarted", "app", appID, "wake_id", out.Instance.WakeID)
				}
			})
			return
		}
		if p.AppID != "" {
			appID, lifecycleChanged := p.AppID, p.LifecycleChanged
			l.submitWork(workAppReconcile, appID, func() {
				reconcileCtx := context.WithoutCancel(ctx)
				if lifecycleChanged {
					l.engine.ReconcileServiceApp(reconcileCtx, appID)
					l.engine.ReconcileWorkerApp(reconcileCtx, appID)
				}
				// app_changed is a fast wake-up only. Read the current app row
				// and acknowledge its durable revision; periodic observation
				// repairs missed notifications after reconnects or restarts.
				l.observeAppScalingPolicy(reconcileCtx, appID)
				if err := l.engine.ReconcileEnvironmentWarmPools(reconcileCtx, appID); err != nil {
					l.log.Warn("sched: warm pool reconcile", "app", appID, "err", err)
				}
			})
		}
		l.log.Debug("app_changed", "payload", n.Payload)
	case db.NotifyDeploymentChanged:
		var p struct {
			DeploymentID string `json:"deployment_id"`
			AppID        string `json:"app_id"`
			To           string `json:"to"`
			Status       string `json:"status"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			l.log.Warn("sched: bad deployment_changed payload", "err", err)
			return
		}
		deploymentID := p.DeploymentID
		if deploymentID == "" && p.Status == string(state.DeployLive) {
			// Older imaged versions carried the deployment id in `to`.
			deploymentID = p.To
		}
		if deploymentID != "" && p.Status != "" {
			if p.Status == string(state.DeploySuperseded) {
				// Stable cutovers and rollbacks retire the old deployment
				// atomically in Postgres, but its already-hot request/function
				// instances are still owned by schedd. Drain them before the
				// next request sees the new live revision; otherwise a Free
				// one-instance plan can return plan_limit_concurrency.
				// Distinct coalescing key from the reconcile submission
				// below: both are keyed on the same deployment id, and a
				// shared key would make the reconcile look like a
				// duplicate of the drain and swallow it.
				id := deploymentID
				deadline := l.now().Add(api.SupersededInstanceDrainGrace)
				l.submitWork(workDeploymentReconcile, "drain\x00"+id, func() {
					l.drainSupersededDeployment(context.WithoutCancel(ctx), id, deadline)
				})
			}
			if p.Status == string(state.DeployLive) {
				// A branch's deployment activates without a boot; boot it
				// now so the branch's first request finds it running. Own
				// key: the boot must not hold up the reconcile below.
				id := deploymentID
				l.submitWork(workDeploymentReconcile, "warm\x00"+id, func() {
					l.engine.WarmEnvironmentBranchDeployment(context.WithoutCancel(ctx), id)
				})
			}
			// Live activates the new mode. Failed/superseded/cancelled signals
			// drain a worker that may have proved readiness immediately before
			// activation failed, while preserving the prior live generation.
			appID := p.AppID
			id := deploymentID
			l.submitWork(workDeploymentReconcile, id, func() {
				reconcileCtx := context.WithoutCancel(ctx)
				l.engine.ReconcileServiceDeployment(reconcileCtx, id)
				l.engine.ReconcileWorkerDeployment(reconcileCtx, id)
				if appID != "" {
					if err := l.engine.ReconcileEnvironmentWarmPools(reconcileCtx, appID); err != nil {
						l.log.Warn("sched: warm pool reconcile after deployment", "app", appID, "deployment", id, "err", err)
					}
				}
			})
		}
		l.log.Debug("deployment_changed", "payload", n.Payload)
	case db.NotifySnapshotPrime:
		var p struct {
			AppID        string `json:"app_id"`
			DeploymentID string `json:"deployment_id"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			l.log.Warn("sched: bad snapshot_prime payload", "err", err)
			return
		}
		if p.AppID == "" || p.DeploymentID == "" {
			l.log.Warn("sched: snapshot_prime missing ids", "payload", n.Payload)
			return
		}
		l.dispatchPrime(ctx, p.AppID, p.DeploymentID)
	case db.NotifyLayerPublished:
		l.dispatchLayerVerify(ctx, n.Payload)
	case db.NotifyCronRunNow:
		// PR-D / issue #791: fire-now wake. The notify payload is
		// informational (the row in cron_fire_now_requests is the
		// source of truth) — drain handles claim + dispatch
		// regardless of which request_id the notify carried. This
		// matches the build_queued notify-loss defense pattern
		// (cmd/imaged consumer: subscriber re-reads the row). The drain
		// runs off the loop (ADR 20261103195512).
		l.submitWork(workCronFireNow, "drain", func() { l.drainPendingFireNowRequests(ctx) })
	case db.NotifyInstanceFailureRelayed:
		// Issue #3359: a peer schedd hosts one of this schedd's instances
		// and relayed vmmd's terminal failure report. Non-owners discard.
		// The destroy waits on the app lock and vmmd, so it runs off the
		// loop (ADR 20261103195512).
		payload := n.Payload
		var report InstanceFailureReport
		key := payload
		if json.Unmarshal([]byte(payload), &report) == nil && report.InstanceID != "" {
			key = report.InstanceID + "/" + report.Kind
		}
		l.submitWork(workInstanceFailure, key, func() {
			if err := l.engine.HandleRelayedInstanceFailure(ctx, payload); err != nil {
				l.log.Warn("sched: relayed instance failure", "err", err)
			}
		})
	case db.NotifyFrameworkReadyRelayed:
		// Hunt 14 H14-104: a peer schedd hosts one of this schedd's instances
		// and relayed vmmd's framework-ready receipt. Non-owners discard.
		if err := l.engine.HandleRelayedFrameworkReady(ctx, n.Payload); err != nil {
			l.log.Warn("sched: relayed framework ready", "err", err)
		}
	case db.NotifyAppDelete:
		// ADR-098: app was deleted. Evict any in-flight wake for
		// the deleted app via the wake coordinator's Forget so
		// followers unwind with ErrAppDeleted instead of waiting
		// for the wake-coord TTL. Multiplexed onto this loop's
		// existing LISTEN (see the SubscribeWithReconnect call
		// above); nil appDelete is a no-op for tests / opt-out.
		if l.appDelete == nil {
			return
		}
		var p struct {
			AppID string `json:"app_id"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			l.log.Warn("sched: bad app_delete payload", "err", err)
			return
		}
		if p.AppID == "" {
			l.log.Warn("sched: app_delete missing app_id", "payload", n.Payload)
			return
		}
		// ADR 20261103164725: unwind in-flight wakes at once; destroying the
		// deleted app's VMs runs on the work pool, not this select loop.
		l.appDelete.forgetWakes(p.AppID)
		appID := p.AppID
		l.submitWork(workAppDelete, appID, func() { l.appDelete.reconcileApp(ctx, appID) })
	case db.NotifyJobChanged:
		var p struct {
			Kind  string `json:"kind"`
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal([]byte(n.Payload), &p); err != nil {
			l.log.Warn("sched: bad job_changed payload", "err", err)
			return
		}
		if p.Kind == "run_cancelled" && p.RunID != "" {
			runID := p.RunID
			l.submitWork(workJobCancel, runID, func() {
				if err := l.engine.ReconcileCancelledJobRun(context.WithoutCancel(ctx), runID); err != nil {
					l.log.Warn("sched: cancelled job cleanup failed", "run", runID, "err", err)
				}
			})
		}
		if l.jobsDispatched && (p.Kind == "created" || p.Kind == "run_created" || p.Kind == "updated") {
			l.runJobsDispatchTick(ctx)
		}
	case db.NotifyOperatorIntent:
		// PR #1099 P2 redesign: operator-intent wake. The notify
		// payload is informational (the row in operator_intents
		// is the source of truth) — the drain handles claim +
		// dispatch regardless of which intent_id the notify
		// carried. Same defense-in-depth pattern as
		// NotifyCronRunNow's handler arm above.
		l.dispatchOperatorIntents(ctx)
	case db.NotifyProfileCapture:
		l.drainProfileCaptures(ctx)
	case db.NotifyEventPublished:
		l.dispatchEventFanoutSweep(ctx)
	}
}

// runReaper builds a read-only snapshot of every instance and applies the idle /
// aggressive / RAM-pressure selectors, delegating each action to the Engine:
//   - ReapIdle → Engine.Park (snapshot + park; snapshot reused on next wake).
//   - ReapAggressive (issue #171) → Engine.Park (snapshot + park) for the
//     surplus above max(min_instances, desired + 1), where desired is
//     derived from the per-app rolling-window RPS signal.
//   - SelectEvictions → Engine.Evict (destroy; next wake cold-boots, ADR-005).
func (l *Loop) runReaper(ctx context.Context) {
	store := l.engine.Store()
	// pg_notify is a wakeup hint, not a durable queue. Reconcile deletion
	// candidates directly from app/account status before the normal app list.
	// The regular app list excludes soft-deleted apps, and the account-deletion
	// state is intentionally outside the idle reaper's live set, so neither
	// path can recover an orphaned VM on its own.
	lifecycle, lifecycleErr := store.ListInstancesForLifecycleReconciliation(ctx, l.engine.OwnerNodeID(), lifecycleReconcileMaxPerTick)
	if lifecycleErr != nil {
		l.log.Warn("reaper: list lifecycle reconciliation candidates", "err", lifecycleErr)
	} else {
		for _, candidate := range lifecycle {
			acted, err := l.engine.ReconcileLifecycleInstance(ctx, candidate.ID)
			if err != nil {
				l.log.Warn("reaper: lifecycle reconciliation", "instance", candidate.ID, "acted", acted, "err", err)
			}
		}
	}
	// Phase 2 / Gate A: scope the reaper to this schedd's owner
	// apps/instances. Empty owner = legacy single-box posture
	// (list everything). Non-empty = per-node slice via the
	// apps_node_id_idx / instances_app_id_idx joins added in
	// migration 00090.
	var apps []state.App
	var err error
	if lists, owner := l.appLists(store), l.engine.OwnerNodeID(); owner != "" {
		apps, err = lists.ListAppsByNodeID(ctx, owner)
	} else {
		apps, err = lists.ListAllApps(ctx)
	}
	if err != nil {
		l.log.Warn("reaper: list apps", "err", err)
		return
	}
	owned := apps[:0]
	for _, app := range apps {
		if l.engine.ownsApp(app) {
			owned = append(owned, app)
		}
	}
	apps = owned
	l.forgetDepartedApps(apps)
	accounts := newReaperAccounts(store)
	// pg_notify is a wakeup hint, not a durable queue. Reconcile parked apps,
	// suspended accounts and accounts at their spend cap (ADR-1162) from the
	// table source of truth on every reaper tick so a restart or missed
	// lifecycle notification cannot leave unbillable VMs live. This runs
	// before the normal idle snapshot.
	// ADR 20261102160622: one bulk read of the strict compute sweep's inputs
	// for the tick, not a live listing and a lease read per instance per app.
	budgetPreload := l.engine.loadStrictComputePreload(ctx, apps)
	// ADR 20261103164725: read the tick's spend caps in one query; most
	// billing subjects have none and need no month total.
	ownerIDs := make([]string, 0, len(apps))
	for _, app := range apps {
		if account, err := accounts.forApp(ctx, app); err == nil {
			ownerIDs = append(ownerIDs, account.ResourceOwnerID())
		}
	}
	l.engine.prefetchSpendCaps(ctx, ownerIDs)
	for _, app := range apps {
		// ADR 20261102205122: an app the sweep has nothing to apply to
		// costs no lock and no reads.
		if !budgetPreload.idle(app, l.engine.financialBudgetNow()) {
			if err := l.engine.reconcileFinancialBudgetStops(ctx, app.ID, budgetPreload); err != nil {
				l.log.Warn("reaper: preview budget stop", "app", app.ID, "err", err)
			}
		}
		mustPark := app.Status == state.AppEvictedCold
		if !mustPark {
			if account, accountErr := accounts.forApp(ctx, app); accountErr == nil {
				mustPark = l.engine.reaperAppMustPark(ctx, app, account)
			} else {
				l.log.Warn("reaper: account lifecycle lookup", "app", app.ID, "account", app.AccountID, "err", accountErr)
			}
		}
		if !mustPark {
			continue
		}
		// An app with nothing live has nothing to park, so it takes no
		// app_park slot. The pool runs four at once and drops the rest: on
		// production-us (rc.319, 2026-11-04) nine parked apps with nothing
		// live filled the slots in the same order every tick, and the same
		// five were dropped every 10 s for hours. Without a preload the app
		// parks as before.
		if budgetPreload.nothingLive(app) {
			continue
		}
		// ADR 20261103164725: whole-app parks run on the work pool, so a
		// suspended or capped account with many apps no longer holds this
		// tick's idle parks and memory-pressure eviction behind them.
		l.dispatchAppPark(ctx, app.ID, "reaper")
	}
	// Warm-pool capacity is a durable desired count, so a missed app_changed
	// notification must not leave an app below its configured resident pool.
	// The bulk candidate read includes pinned environment targets and retained
	// paused rows. Shared App settings alone cannot decide whether to retry a
	// pool fill or cleanup. An unavailable candidate read retries all owned apps.
	var warmPoolApps map[string]struct{}
	if reader, ok := store.(state.WarmPoolReconciliationStore); ok {
		ids, err := reader.WarmPoolReconciliationAppIDs(ctx, l.engine.OwnerNodeID())
		if err != nil {
			l.log.Warn("reaper: warm pool candidates", "err", err)
		} else {
			warmPoolApps = make(map[string]struct{}, len(ids))
			for _, id := range ids {
				warmPoolApps[id] = struct{}{}
			}
		}
	}
	for _, app := range apps {
		if warmPoolApps != nil {
			if _, candidate := warmPoolApps[app.ID]; !candidate {
				continue
			}
		}
		if err := l.engine.ReconcileEnvironmentWarmPools(ctx, app.ID); err != nil {
			l.log.Warn("reaper: warm pool reconcile", "app", app.ID, "err", err)
		}
	}
	// G7 conntrack warm (spec §17): if the FlowCounter is also a Warm-able
	// reader (the production flowcount.Reader is), feed it every live
	// instance up front so Open calls below are cheap map lookups. The
	// type assertion keeps the FlowCounter interface narrow — test mocks
	// that don't implement Warm are simply skipped, preserving the
	// existing test surface. Either failure falls through to
	// LastRequest-only reaping per the fail-open contract pinned by
	// TestRunReaperFlowCounterErrorFailsOpen.
	if warmer, ok := l.flowCounts.(interface {
		Warm(context.Context, []state.Instance) error
	}); ok {
		var all []state.Instance
		var err error
		if owner := l.engine.OwnerNodeID(); owner != "" {
			all, err = store.ListLiveInstancesByNodeID(ctx, owner)
		} else {
			all, err = store.ListAllInstances(ctx)
		}
		if err != nil {
			l.log.Warn("reaper: list all instances for warm", "err", err)
		} else if warmErr := warmer.Warm(ctx, all); errors.Is(warmErr, flowcount.ErrUnavailable) {
			// A host without conntrack (the split-box control plane) can
			// never count flows; say so once instead of every tick.
			l.flowReaderUnavailable.Do(func() {
				l.log.Info("reaper: conntrack unavailable; idle reaping uses compute telemetry and last request", "err", warmErr)
			})
		} else if warmErr != nil {
			l.log.Warn("reaper: warm flow reader", "err", warmErr)
		}
	}
	now := l.now()
	var activityByInstance map[string]InstanceActivity
	if l.instanceActivity != nil {
		activityByInstance = l.instanceActivity.SnapshotActivity(now)
	}
	// snapshot is a point-in-time view of every instance on the
	// box. The three selectors below (ReapIdle, ReapAggressive,
	// SelectEvictions) all read from this same slice. IMPORTANT:
	// the snapshot does NOT reflect state changes made by the
	// Engine.Park / Engine.Evict calls below — those selectors
	// are stateless over a []InstanceInfo. For scale-down flows
	// this is benign (each successful Park reduces the resident
	// set and the next selector sees a smaller pool via the store,
	// not the snapshot). For test determinism this is also why
	// `now := l.now()` (vs `time.Now()`) was lifted here: the
	// integration tests pin all selectors to the same instant.
	var snapshot []InstanceInfo
	// Legacy values initialize the carriers; immutable deployment policies
	// replace them before any selector runs. Prewarm remains production-only.
	appPrewarmFloor := map[string]int{}
	// A fired prewarm is a temporary residency floor. Without this overlay,
	// an early restore could be immediately parked by the idle reaper before
	// the advertised demand window begins. The store query is optional during
	// rolling upgrades; permanent app/deployment floors remain unchanged.
	var prewarmStore state.PrewarmStore
	if candidate, ok := store.(state.PrewarmStore); ok {
		prewarmStore = candidate
	}
	// ADR 20261102160622: every owned app's floor in one query when the store
	// can; a failed or missing bulk read reads per app as before.
	bulkFloors := false
	if reader, ok := store.(state.PrewarmFloorsReader); ok && prewarmStore != nil && len(apps) > 0 {
		ids := make([]string, 0, len(apps))
		for _, a := range apps {
			ids = append(ids, a.ID)
		}
		if floors, floorErr := reader.ActivePrewarmFloors(ctx, ids, now); floorErr != nil {
			l.log.Warn("reaper: bulk prewarm floor lookup; reading per app", "err", floorErr)
		} else {
			for id, floor := range floors {
				appPrewarmFloor[id] = max(floor, 0)
			}
			bulkFloors = true
		}
	}
	for _, a := range apps {
		if prewarmStore != nil && !bulkFloors {
			if temporary, floorErr := prewarmStore.ActivePrewarmFloor(ctx, a.ID, now); floorErr != nil {
				l.log.Warn("reaper: prewarm floor lookup", "app", a.ID, "err", floorErr)
			} else {
				appPrewarmFloor[a.ID] = max(temporary, 0)
			}
		}
	}
	liveByApp := l.reaperLiveInstances(ctx, store, apps)
	probeWakes := l.recentPlatformProbeWakes(ctx, now)
	managedCaches := l.reaperManagedCaches(ctx, store, apps)
	spareApps := map[string]spareApp{}
	for _, a := range apps {
		plan := api.Plan("")
		ladderHold := false
		if acct, err := accounts.forApp(ctx, a); err == nil {
			plan = acct.Plan
			// The subject meterd's quiet pause release decides with.
			ladderHold = l.engine.idleLadderReleased(platformflags.Subject{AccountID: a.AccountID, Plan: string(acct.Plan), OrgID: a.OrgID})
		}
		if spare, ok := spareAppFor(a, plan); ok {
			spareApps[a.ID] = spare
		}
		instances := liveByApp[a.ID]
		if liveByApp == nil {
			if instances, err = store.ListInstancesForApp(ctx, a.ID); err != nil {
				continue
			}
		}
		for _, ins := range instances {
			// The fallback ListInstancesForApp is also used by dashboard
			// and audit surfaces, so it intentionally returns terminal
			// rows, and the live listing still carries draining ones. The
			// reaper must apply the same live-state filter as
			// ListAllInstances before warming conntrack or asking for a
			// flow count; terminal rows have no veth and can otherwise
			// flood the log and monopolise this synchronous loop, starving
			// snapshot_prime notifications.
			if !reaperInstanceState(state.State(ins.State)) {
				continue
			}
			lastRequest := ins.LastRequestAt
			var inflightRequests int64
			ladderLevel := 0
			if activity, ok := activityByInstance[ins.ID]; ok {
				inflightRequests = activity.Inflight
				ladderLevel = activity.IdleLadderLevel
				if activity.LastRequest.After(lastRequest) {
					lastRequest = activity.LastRequest
				}
			}
			// G7 flow count (spec §17): the conntrack reader is the
			// production source; nil/error falls back to 0 so a flow-source
			// glitch fails open (LastRequest-only path; safe default).
			var open int64
			flowCountDegraded := false
			var flowSummaries []flowcount.FlowSummary
			flowSummaryDegraded := false
			if l.flowCounts != nil {
				if v, err := l.openFlows(ctx, ins.ID); err == nil {
					open = v
				} else {
					flowCountDegraded = true
					l.log.Warn("reaper: flow count", "instance", ins.ID, "err", err)
				}
				if snapshotter, ok := l.flowCounts.(flowcount.Snapshotter); ok {
					rows, err := snapshotter.Snapshot(ctx, ins.ID)
					if err != nil {
						flowSummaryDegraded = true
						l.log.Warn("reaper: flow summary", "instance", ins.ID, "err", err)
					} else {
						flowSummaries = rows
					}
				}
			}
			snapshot = append(snapshot, InstanceInfo{
				Instance: ins.ID,
				AppID:    ins.AppID,
				Plan:     plan,
				State:    state.State(ins.State),
				// ADR-072: carrier for the post-snapshot
				// app-wide max floor enrichment. Empty on legacy
				// rows that pre-date the per-deployment column.
				DeploymentID:    ins.DeploymentID,
				RAMMB:           ins.RAMMB,
				LastRequest:     lastRequest,
				Started:         ins.StartedAt,
				ProbeWakeDoneAt: probeWakes[ins.ID],
				IdleTimeoutS:    a.IdleTimeoutS,
				ManagedCache:    managedCaches[a.ID],
				AppType:         string(a.Type),
				NodeID:          ins.NodeID,
				// Filled with the pinned environment policy below.
				MinInstances:           planCappedFloor(plan, a.EffectiveMinInstances()),
				WarmPoolSize:           a.WarmPoolSize,
				ConfiguredMinInstances: a.EffectiveMinInstances(),
				PrewarmMinInstances:    appPrewarmFloor[a.ID],
				OpenConns:              open,
				InflightRequests:       inflightRequests,
				RequestCount:           ins.RequestCount,
				FlowSummaries:          flowSummaries,
				FlowSummaryDegraded:    flowSummaryDegraded,
				FlowCountDegraded:      flowCountDegraded,
				TailCount:              ins.TailCount,
				WorkloadClass:          a.WorkloadClass,
				// PR-C (issue #462): per-app scale-in cooldown
				// carrier fields. Same value across all rows of
				// one app — sourced from apps.last_scale_in_at,
				// apps.last_scale_out_at, and ScaleInCooldownS.
				LastScaleInAt:    a.LastScaleInAt,
				LastScaleOutAt:   a.LastScaleOutAt,
				ScaleInCooldownS: state.ScalingPolicyOrDefault(a.ScalingPolicy).ScaleInCooldownS,
				// Issue #475: per-app eviction tier (best_effort
				// | reserved). Same carrier semantics as
				// MinInstances — identical across all instances of
				// one app, sourced from apps.eviction_priority, and
				// consulted by SelectEvictions' tier comparator.
				// Default 'best_effort' preserves pre-#475 LRU
				// behaviour bit-for-bit (the empty-string fallback
				// in the sort comparator handles pre-PR rows).
				EvictionPriority: a.EvictionPriority,
				// Issue #72 / ADR-125: instance mode is the
				// reaper-exempt predicate for mirror VMs. The
				// reaper's ReapIdle consults Mode and skips
				// mode='mirror' rows; the sampler mirrors the
				// same skip on the biller side. Sourced from
				// state.Instance.Mode; pre-feature rows carry
				// 'normal' so this is a no-op for every existing
				// customer until a mirror goroutine wakes a
				// mode='mirror' VM via Engine.AdmitInstance.
				Mode:            ins.Mode,
				IdleLadderLevel: ladderLevel,
				IdleLadderHold:  ladderHold,
			})
		}
	}
	// Select immutable workload settings and original lifetime once per
	// deployment. Floors are shared within that lifetime, never across stages.
	appDeploymentFloor := l.enrichReaperEnvironmentPolicies(ctx, apps, snapshot, appPrewarmFloor)
	l.spare.replace(spareApps, snapshot)
	snapshot = l.drainSupersededReaperRows(ctx, snapshot)
	// Capture the causal snapshot before any park/eviction mutates the
	// instance set. The observation is best-effort and never changes the
	// lifecycle decision if the audit write is unavailable.
	l.recordRunningReasonObservations(ctx, apps, snapshot, now)
	l.engine.publishPressureParkCandidates(SelectPressureParkCandidates(now, snapshot), now)
	// instanceToApp (PR-C review fix): O(N) instance→app map shared
	// between the idle and aggressive reaper branches. The pre-PR-C
	// idle branch was O(N×M) (each parked ID linear-scanned the
	// snapshot) and the aggressive branch built the same map
	// locally — hoisting here is O(N+M) for the whole reaper.
	instanceToApp := make(map[string]string, len(snapshot))
	instanceIsProduction := make(map[string]bool, len(snapshot))
	instanceInfoByID := make(map[string]InstanceInfo, len(snapshot))
	for _, s := range snapshot {
		instanceInfoByID[s.Instance] = s
		instanceToApp[s.Instance] = s.AppID
		instanceIsProduction[s.Instance] = reaperProductionScope(s.Scope) && !s.PolicyUnavailable
	}
	// PR-C (issue #462): per-app stamp after a successful park. We
	// group the idle park list by app so we stamp ONCE per app per
	// tick (the column is a per-app stamp; one park from each app is
	// enough to drive the cooldown consult on the next tick). The
	// "stamp missed" direction is safe — the consult bypasses
	// cooldown on a NIL stamp.
	// cooldownHeldByApp (P1D): per-tick shared set for the
	// cooldown_held metric emission. ReapIdle (run first) populates
	// this with apps it skipped due to cooldown; ReapAggressive
	// (run second) consults the set before its own emission so the
	// same app in the same tick is counted once. See reaper.go for
	// the load-bearing contract.
	idleParkByApp := map[string]struct{}{}
	idleParkByEnvironment := map[string]InstanceInfo{}
	cooldownHeldByApp := map[string]struct{}{}
	// ADR-20261021215353: quiet between_requests instances freeze before
	// their idle timeout; ReapIdle only selects instances past it.
	l.earlyFreezeFromReaper(ctx, snapshot, now, func(id string) int { return activityByInstance[id].ResidentMB })
	l.observeIdleLadderHeld(snapshot, now)
	for _, id := range ReapIdle(now, snapshot, l.ops, cooldownHeldByApp) {
		// ADR-1151: an eligible instance freezes in place instead of
		// parking; anything else parks as before. An instance the idle
		// ladder held reached L5 and parks (ADR-20261107122928).
		ladderHeld := instanceInfoByID[id].idleLadderHeld()
		if ladderHeld || !l.freezeFromReaper(ctx, id, activityByInstance[id].ResidentMB) {
			if err := l.reaperShutdown(ctx, instanceInfoByID, id, false); err != nil {
				if !errors.Is(err, ErrParkActivity) {
					l.log.Warn("reaper: idle park", "instance", id, "err", err)
				}
				continue
			}
			if ladderHeld {
				l.observeIdleLadderPark()
			}
		}
		if instance, ok := instanceInfoByID[id]; ok {
			idleParkByEnvironment[reaperEnvironmentKey(instance)] = instance
		}
		// Issue #475: per-tier eviction counter. The idle path is
		// the per-app floor's friend — both 'best_effort' and
		// 'reserved' instances get parked after their idle
		// timeout, so the metric observation is keyed by the
		// InstanceInfo's EvictionPriority (the empty-string
		// fallback here would never produce a real label value —
		// ResolvePriority falls back to 'best_effort' to match the
		// pre-#475 default).
		if tier, ok := resolvePriority(instanceInfoByID, id); ok {
			if counter := l.ops.EvictedPriority(tier, "idle"); counter != nil {
				counter.Inc()
			}
		}
		if tier, ok := resolveTenantTier(instanceInfoByID, id); ok {
			if counter := l.ops.EvictionFired(tier, "idle"); counter != nil {
				counter.Inc()
			}
		}
		// O(1) lookup via the hoisted instance→app map.
		if appID, ok := instanceToApp[id]; ok && instanceIsProduction[id] {
			idleParkByApp[appID] = struct{}{}
		}
	}
	for _, instance := range idleParkByEnvironment {
		l.stampReaperScaleIn(ctx, instance)
	}
	for appID := range idleParkByApp {
		// Issue #557 closure / ADR-072: emit a
		// `instances.parked_min_instances_released` audit row when
		// the app-wide max floor (post-enrichment) has dropped
		// below the previous tick's floor AND this tick actually
		// parked ≥1 instance for the app. The pre-#557 audit
		// emit lived in runReaperAggressive's
		// `floorByApp > postPark` branch, which is structurally
		// unsatisfiable (ReapAggressive's `limit` arithmetic
		// never parks below the floor it was given). The idle
		// path is the only branch that genuinely drops below
		// the floor — keyed on lastFloorByApp vs the new
		// app-wide max floor. Pre-#557 this case was silent;
		// operators couldn't tell whether the bill change came
		// from traffic or from a PATCH.
		if l.lastFloorByApp != nil {
			if prev, ok := l.lastFloorByApp[appID]; ok && prev > appDeploymentFloor[appID] {
				l.emitFloorReleasedAudit(ctx, appID, prev, appDeploymentFloor[appID], now)
			}
		}
	}
	// Stamp the per-app floor after the idle branch consumes
	// lastFloorByApp so the next tick's consult is fresh. Guarded
	// on the field being non-nil so tests that don't care can skip
	// the bookkeeping without nil-deref'ing.
	if l.lastFloorByApp == nil {
		l.lastFloorByApp = map[string]int{}
	}
	for _, a := range apps {
		l.lastFloorByApp[a.ID] = appDeploymentFloor[a.ID]
	}

	// Aggressive scale-down (issue #171). Park the surplus above
	// max(min_instances, desired + 1) where desired comes from the
	// per-app rolling-window RPS signal. Apps with no autoscale
	// target are absent from desiredByApp and ReapAggressive
	// skips them — ReapIdle owns their cooldown.
	//
	// Per-tick park cap (MaxParksPerTickPerApp = 8) prevents one
	// tick from blocking the reaper for `cap × ~150 ms` during a
	// sudden-scale-down storm.
	if l.recentLoad != nil && l.reaperAggressive {
		l.runReaperAggressive(ctx, apps, snapshot, instanceToApp, cooldownHeldByApp, now)
	}

	l.parkExpiredFrozen(ctx, snapshot, now)
	l.settleSeededFrozen(snapshot, activityByInstance)
	// ADR 20261031143521: compress frozen VMs on nodes near their RAM
	// ceiling before eviction looks at nodes over it.
	l.engine.CompressFrozenForDensity(ctx, now)
	l.evictForMeasuredMemory(ctx, snapshot, activityByInstance, now)
	for _, id := range reservationEvictions(l.engine.Ledger(), now, snapshot) {
		if err := l.engine.EvictUnderPressure(ctx, id, EvictionReasonRAMPressure); err != nil {
			l.log.Warn("reaper: eviction", "instance", id, "err", err)
			continue
		}
		// Issue #475: per-tier eviction counter. The RAM-pressure
		// path is the load-bearing observation for #475 — the
		// success criterion is best_effort≫reserved on
		// schedd_evicted_priority_total{reason="eviction_ram"}.
		// A reserved instance showing up here means the box
		// exhausted every best_effort candidate and had to fall
		// through to the reserved tier; the alert is on a
		// non-zero rate over a 5-minute window.
		if tier, ok := resolvePriority(instanceInfoByID, id); ok {
			if counter := l.ops.EvictedPriority(tier, "eviction_ram"); counter != nil {
				counter.Inc()
			}
		}
		if tier, ok := resolveTenantTier(instanceInfoByID, id); ok {
			if counter := l.ops.EvictionFired(tier, "ram_pressure"); counter != nil {
				counter.Inc()
			}
		}
	}
}

// dispatchReaper runs the reaper tick off the loop's select goroutine
// (ADR-191 amendment). runReaper parks, stops, evicts, reconciles lifecycle
// and warm pools sequentially. A park that captures a snapshot took up to 35 s
// on production-us (p90 22.75 s over 405 parks in 24 h), so one tick held the
// loop, and with it every wake notification, watchdog sweep and heartbeat on
// the node, for as long as its parks took. The tick stays one sequential task
// with the same park order and timing. A tick that fires while the previous
// one is still running coalesces into it. Everything the reaper keeps on Loop
// (lastFloorByApp, runningReasonStates) is touched only by this task.
func (l *Loop) dispatchReaper(ctx context.Context) {
	l.submitWork(workReaper, "tick", func() { l.runReaper(ctx) })
}

// parkFromReaper keeps a slow or wedged snapshot from monopolising Loop.Run.
// Engine.Park remains the single lifecycle owner; this wrapper only supplies
// the reaper-specific deadline so the existing STOPPED/error transition runs
// through the normal Engine path when the deadline expires.
//
// The tick snapshot can be minutes old by the time a later park of the same
// tick runs (each park takes up to reaperParkTimeout), so the engine re-checks
// the choice against fresh activity under the app lock (ADR-20261024090000).
// allowNewRequests is true for scale-in, whose instances may still take
// traffic; then only work in flight keeps an instance.
func (l *Loop) parkFromReaper(ctx context.Context, info InstanceInfo, allowNewRequests bool) error {
	parkCtx, cancel := context.WithTimeout(ctx, reaperParkTimeout)
	defer cancel()
	guest := l.freshGuestActivity(info.Instance)
	if info.probeOnly() {
		// A probe-only instance's open flows are the gateway's keep-alive
		// connections (ADR-20261116120000 §3); only work in flight or a
		// new request keeps it.
		guest = l.requestsInFlight(info.Instance)
	}
	return l.engine.ParkIdle(parkCtx, info.Instance, IdleParkCheck{
		LastRequest:      info.LastRequest,
		RequestCount:     info.RequestCount,
		AllowNewRequests: allowNewRequests,
		Guest:            guest,
	})
}

// recentPlatformProbeWakes reads the probe wake ledger for the reaper tick:
// each instance's latest unbilled health probe end. A store without the
// ledger, or a failed read, leaves every instance on its idle timeout.
func (l *Loop) recentPlatformProbeWakes(ctx context.Context, now time.Time) map[string]time.Time {
	ledger, ok := l.engine.store.(state.PlatformProbeWakeStore)
	if !ok {
		return nil
	}
	wakes, err := ledger.RecentPlatformProbeWakes(ctx, now.Add(-api.ProtectionProbeWakeLookback))
	if err != nil {
		l.log.Warn("reaper: platform probe wakes", "err", err)
		return nil
	}
	return wakes
}

// supersededDrainPoll is how often a superseded release's busy instances are
// checked again during SupersededInstanceDrainGrace.
var supersededDrainPoll = time.Second

// drainSupersededDeployment parks a superseded release's instances once the
// requests they already serve have finished. Idle instances park at once;
// one whose guest reports requests in flight (or waitUntil tasks) is checked
// again every supersededDrainPoll until deadline, then drained as before.
// The wait is re-scheduled rather than slept so it holds no work slot; a
// dropped re-submission is repaired by drainSupersededReaperRows.
//
// A managed cache is the exception (ADR-20261116192126 amendment 9): its
// replaced VM gets no grace and is stopped, not parked, because its writes
// are paused and the new VM already holds the data, so every read it still
// answers is stale (parkIdleSupersededInstances, drainDeploymentInstances).
func (l *Loop) drainSupersededDeployment(ctx context.Context, deploymentID string, deadline time.Time) {
	if busy := l.parkIdleSupersededInstances(ctx, deploymentID); busy > 0 && l.now().Before(deadline) && ctx.Err() == nil {
		time.AfterFunc(supersededDrainPoll, func() {
			l.submitWork(workDeploymentReconcile, "drain\x00"+deploymentID, func() {
				l.drainSupersededDeployment(ctx, deploymentID, deadline)
			})
		})
		return
	}
	l.engine.drainDeploymentInstances(ctx, deploymentID, true)
}

// parkIdleSupersededInstances parks the deployment's running request
// instances that serve nothing now and reports how many still have requests
// in flight. It reports none, so the caller drains at once, when the app is
// at its concurrency cap: waiting would refuse the new release's wakes.
// The cap includes the rollout overlap (ADR-199): the superseded release
// draining beside the new one is that overlap, and without it an app at the
// default max_concurrency of 1 (old + new = 2) never got the grace, so every
// deploy still cut its in-flight requests (prod test 2026-11-15).
func (l *Loop) parkIdleSupersededInstances(ctx context.Context, deploymentID string) int {
	e := l.engine
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil || runsManagedValkey(dep) {
		// A managed cache waits for nothing: drainDeploymentInstances stops
		// its replaced VM at once (ADR-20261116192126 amendment 9).
		return 0
	}
	app, err := e.store.AppByID(ctx, dep.AppID)
	// Only the app's owner scheduler parks its instances, as
	// drainDeploymentInstances requires. Every schedd receives
	// deployment_changed; a non-owner that parked the instance first left the
	// owner's park a no-op, so the owner's reservation was never released and
	// later explicit admissions were refused at the cap (prod test
	// 2026-11-15: immediate-rollout verification 429s after canaries).
	if err != nil || !e.ownsApp(app) || e.ledger.Concurrency(app.ID) >= max(app.MaxConcurrency, 1)+api.RolloutConcurrencyGrant {
		return 0
	}
	instances, err := e.store.ListInstancesForApp(ctx, app.ID)
	if err != nil {
		return 0
	}
	busy := 0
	for _, ins := range instances {
		if ins.DeploymentID != deploymentID || ins.State != string(state.StateRunning) || ins.Mode == string(state.InstanceModeWorker) {
			continue
		}
		err := e.ParkIdle(ctx, ins.ID, IdleParkCheck{
			LastRequest: ins.LastRequestAt, RequestCount: ins.RequestCount, AllowNewRequests: true,
			Guest: l.requestsInFlight(ins.ID),
		})
		if errors.Is(err, ErrParkActivity) {
			busy++
		}
	}
	return busy
}

// requestsInFlight is freshGuestActivity without open connections: the
// gateway keeps idle keep-alive connections to every instance, which would
// hold a superseded instance for the whole grace.
func (l *Loop) requestsInFlight(instance string) func(context.Context) (GuestActivity, bool) {
	fresh := l.freshGuestActivity(instance)
	if fresh == nil {
		return nil
	}
	return func(ctx context.Context) (GuestActivity, bool) {
		guest, ok := fresh(ctx)
		guest.OpenConns = 0
		return guest, ok
	}
}

// freshGuestActivity reads the newest vmmd activity and conntrack flow count
// for instance. A source that is not wired or fails reports nothing, as in
// the tick: the durable row still applies.
func (l *Loop) freshGuestActivity(instance string) func(context.Context) (GuestActivity, bool) {
	if l.instanceActivity == nil && l.flowCounts == nil {
		return nil
	}
	return func(ctx context.Context) (GuestActivity, bool) {
		var guest GuestActivity
		ok := false
		if l.instanceActivity != nil {
			if activity, found := l.instanceActivity.SnapshotActivity(l.now())[instance]; found {
				guest.Inflight, guest.LastRequest, ok = activity.Inflight, activity.LastRequest, true
			}
		}
		if l.flowCounts != nil {
			if open, err := l.openFlows(ctx, instance); err == nil {
				guest.OpenConns, ok = open, true
			}
		}
		return guest, ok
	}
}

// reaperShutdown (M-2 / //code-review PR #1202 finding #8) is the
// mode-aware dispatcher the cron-loop reaper uses to shut down
// instances. Worker / job instances must go through
// Engine.StopInstance (signal-and-grace, no snapshot) so the
// guest-init Supervisor has a chance to run the customer's
// StopSignal handler before the engine escalates to SIGKILL.
// Request / service / mirror instances still go through
// Engine.Park (snapshot-and-park) — the snapshot cache is what
// makes the next wake cheap, and ADR-005 pins cold-boot as the
// fallback, not the primary path.
//
// Today's reaper exemption (finding #5) means worker / job / service
// IDs are not normally returned by ReapIdle / ReapAggressive —
// but the dispatcher is still load-bearing for the cron-loop
// paths the exemption does not cover: a future "max-worker-count"
// reaper rule, an admin operator force_stop on a worker, or any
// cron-loop shutdown primitive added in M-4 / M-5. Putting the
// dispatch at the shared call site means the routing is correct
// the first time, instead of being retro-fitted under each new
// reaper rule.
//
// The mode lookup walks the snapshot the reaper built earlier in
// the tick — a benign race exists if a different cron-loop tick
// mutated the instance between ReapIdle returning and
// reaperShutdown running, but the worst-case outcome is the
// dispatcher parks instead of stops (or vice versa), and both
// paths converge on STOPPED. ReaperParkTimeout bounds the
// synchronous call regardless of which engine path runs.
func (l *Loop) reaperShutdown(ctx context.Context, infos map[string]InstanceInfo, instanceID string, allowNewRequests bool) error {
	info := l.infoForShutdown(infos, instanceID)
	switch state.InstanceMode(info.Mode) {
	case state.InstanceModeWorker, state.InstanceModeJob:
		return l.stopInstanceFromReaper(ctx, instanceID)
	default:
		return l.parkFromReaper(ctx, info, allowNewRequests)
	}
}

// infoForShutdown looks up the InstanceInfo for id in the reaper
// snapshot. Falls back to a bare entry (empty Mode, which InstanceMode
// treats as ModeNormal, so the dispatcher parks) when the snapshot has no
// entry for id — a benign race covered in reaperShutdown's doc comment.
// A bare entry has no activity to compare, so any newer request keeps the
// instance unless allowNewRequests.
func (l *Loop) infoForShutdown(infos map[string]InstanceInfo, instanceID string) InstanceInfo {
	if info, ok := infos[instanceID]; ok {
		return info
	}
	return InstanceInfo{Instance: instanceID}
}

// indexInstanceInfos keys a reaper snapshot by instance ID. The reaper looks
// up each instance it parks or evicts; scanning the snapshot for each made a
// mass park quadratic in the node's instances (ADR 20261103094355). A
// snapshot holds each instance once.
func indexInstanceInfos(snapshot []InstanceInfo) map[string]InstanceInfo {
	infos := make(map[string]InstanceInfo, len(snapshot))
	for _, info := range snapshot {
		infos[info.Instance] = info
	}
	return infos
}

// stopInstanceFromReaper is the reaper-side wrapper around
// Engine.StopInstance. Same reaperParkTimeout cap as
// parkFromReaper so a wedged guest-init can't pin the cron loop
// for longer than the idle-path budget. The StopOptions pick
// SIGTERM (default per ADR-138 §Decision 1) and a 30 s grace
// window — matches the per-plan DefaultStopGracePeriodS for the
// Hobby tier; Pro / Scale get the same 30 s here because the
// cron-loop shutdown is operator-driven and shouldn't out-grace
// a customer's intentional force-stop.
func (l *Loop) stopInstanceFromReaper(ctx context.Context, instanceID string) error {
	stopCtx, cancel := context.WithTimeout(ctx, reaperParkTimeout)
	defer cancel()
	_, err := l.engine.StopInstance(stopCtx, instanceID, StopOptions{
		Signal:       int32(syscall.SIGTERM),
		GraceSeconds: 30,
	})
	return err
}

// reaperInstanceState mirrors the SQL partial-index predicate used by
// ListAllInstances. Keeping the filter at the per-app expansion site is
// necessary because ListInstancesForApp deliberately has a broader contract.
// drainSupersededReaperRows repairs a superseded deployment's drain when the
// deployment_changed notification was missed or its park failed (production-us
// hunt #8: superseded instances stayed resident and billed until the idle
// timeout). Instances of cancelled or failed deployments are evicted the same
// way (hunt #9). The rows leave the snapshot so the idle and pressure
// selectors do not act on the same instances in this tick.
func (l *Loop) drainSupersededReaperRows(ctx context.Context, snapshot []InstanceInfo) []InstanceInfo {
	kept := snapshot[:0]
	drained := map[string]struct{}{}
	for _, row := range snapshot {
		switch {
		case !row.DeploymentSuperseded && !row.DeploymentEnded:
			kept = append(kept, row)
			continue
		case row.State != state.StateRunning && row.State != state.StateWaking && row.State != state.StateColdBooting:
			// drainDeploymentInstances leaves snapshotting and warm rows to
			// their own lifecycle paths; keep them selectable.
			kept = append(kept, row)
			continue
		}
		if _, done := drained[row.DeploymentID]; done {
			continue
		}
		drained[row.DeploymentID] = struct{}{}
		l.log.Info("reaper: drain superseded deployment", "app", row.AppID, "deployment", row.DeploymentID, "ended", row.DeploymentEnded)
		drainCtx, cancel := context.WithTimeout(ctx, reaperParkTimeout)
		l.engine.drainDeploymentInstances(drainCtx, row.DeploymentID, !row.DeploymentEnded)
		cancel()
	}
	return kept
}

func reaperInstanceState(s state.State) bool {
	switch s {
	case state.StateRunning, state.StateWaking, state.StateColdBooting, state.StateSnapshotting, state.StateWarm:
		return true
	case state.StateFrozen:
		// ReapIdle skips frozen rows; the reaper parks them after FrozenTTL
		// and memory-pressure eviction takes them first (ADR-1151).
		return true
	case state.StateDraining:
		// A durable runtime-config refresh owns this row until route and
		// in-flight request drains finish; idle reaping must not park it.
		return false
	default:
		return false
	}
}

// resolvePriority looks up the per-app EvictionPriority for an
// instance id from the carriers built in runReaper. The boolean
// return is false when the id is not in the snapshot (a benign
// race: the instance was already parked by an earlier branch in
// the same tick). The empty-string snap to 'best_effort' for
// pre-#475 carriers (whose reaper tick lands before the column has
// been backfilled) flows through state.EvictionPriorityOrBestEffort
// so the metric observation matches the same bucket the INSERT
// path stamps on a fresh row.
func resolvePriority(infos map[string]InstanceInfo, instanceID string) (string, bool) {
	s, ok := infos[instanceID]
	if !ok {
		return "", false
	}
	return state.EvictionPriorityOrBestEffort(s.EvictionPriority), true
}

// resolveTenantTier returns the plan label carried by an instance snapshot.
// The boolean is false when the instance disappeared between snapshot and
// park, which keeps metric counts tied to successful, identifiable operations.
func resolveTenantTier(infos map[string]InstanceInfo, instanceID string) (string, bool) {
	s, ok := infos[instanceID]
	if !ok {
		return "", false
	}
	switch s.Plan {
	case api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale:
		return string(s.Plan), true
	default:
		return "unknown", true
	}
}

// runReaperAggressive (issue #171) is the per-tick body of the
// aggressive scale-down path. Builds desiredByApp from the
// rolling-window RPS signal, calls ReapAggressive, and parks the
// returned candidates with a per-app per-tick cap. Emits one
// audit row per app that parked ≥ 1 instance, and one metric
// observation per app per tick. Carved out of runReaper so the
// behaviour is unit-testable without a clock / DB round-trip on
// the full reaper body.
func (l *Loop) runReaperAggressive(ctx context.Context, apps []state.App, snapshot []InstanceInfo, instanceToApp map[string]string, cooldownHeldByApp map[string]struct{}, now time.Time) {
	infos := indexInstanceInfos(snapshot)
	// The existing load feed is app-wide production telemetry. A stage needs
	// an explicit environment load signal before aggressive scale-in can use
	// it; idle reaping still uses the stage's own floor and pinned policy.
	productionSnapshot := make([]InstanceInfo, 0, len(snapshot))
	for _, row := range snapshot {
		if reaperProductionScope(row.Scope) && !row.PolicyUnavailable {
			productionSnapshot = append(productionSnapshot, row)
		}
	}
	snapshot = productionSnapshot
	// PR-C review fix: instanceToApp is built once in runReaper
	// (O(N)) and threaded through here. Previously this function
	// built its own copy — cheap but a second O(N) walk on every
	// tick for no reason.
	// consideredAppIDs: every autoscale-enabled multi-instance app
	// with a fresh load observation gets exactly one metric
	// observation per tick (either `park` or `keep`). Apps without
	// a signal defer to ReapIdle — no metric, no audit.
	// desiredByApp: subset of considered apps where the rolling
	// signal says we need > 0 instances. ReapAggressive is only
	// asked about these apps. An app in consideredAppIDs but
	// absent from desiredByApp means desired=0 — the signal says
	// "park everything down to floor+1".
	consideredAppIDs := map[string]struct{}{}
	desiredByApp := map[string]int{}
	vmmdInflightByApp := map[string]int64{}
	fleetRPS := l.fleetRates.observe(runningReaperInstances(snapshot), now)
	planByApp := map[string]api.Plan{}
	for _, s := range snapshot {
		if s.State != state.StateRunning {
			continue
		}
		vmmdInflightByApp[s.AppID] += s.InflightRequests
		if planByApp[s.AppID] == "" {
			planByApp[s.AppID] = s.Plan
		}
	}
	for _, a := range apps {
		// Skip apps that don't participate in the aggressive path:
		// single-instance apps can't exceed max(min_instances,
		// desired+1) > 1 anyway, and apps with no autoscale target
		// fall through to ReapIdle for the timeout-based cooldown.
		if a.MaxConcurrency <= 1 {
			continue
		}
		if a.AutoscaleTargetRPS <= 0 {
			continue
		}
		// Always record desired (even when 0) so ReapAggressive
		// can compute the surplus above max(floor, desired + 1).
		// Apps absent from desiredByApp would be SKIPPED by
		// ReapAggressive (the function's contract: apps not in the
		// map defer to ReapIdle), which would silently keep all 5
		// instances of a 100→0 rps burst alive.
		desired, observed := l.recentLoad.RecentDesiredReplicasWithSignal(a.ID, now, a.AutoscaleTargetRPS)
		if !observed {
			continue
		}
		if demand := l.inflightDemandReplicas(a, planByApp[a.ID], vmmdInflightByApp[a.ID], now); demand > desired {
			desired = demand
		}
		// H4-70: the local gateway and vmmd see only this node's share.
		if demand := fleetDemandReplicas(fleetRPS[a.ID], a.AutoscaleTargetRPS); demand > desired {
			desired = demand
		}
		consideredAppIDs[a.ID] = struct{}{}
		desiredByApp[a.ID] = desired
	}
	if len(consideredAppIDs) == 0 {
		return
	}
	// ReapAggressive returns instance IDs in oldest-LastRequest
	// first order (per the freshness-floor direction). Group by
	// app_id so the per-tick cap applies per-app, not globally.
	parkByApp := map[string][]string{}
	if len(desiredByApp) > 0 {
		for _, id := range ReapAggressive(now, snapshot, desiredByApp, l.ops, cooldownHeldByApp) {
			appID := instanceToApp[id]
			if appID == "" {
				continue
			}
			parkByApp[appID] = append(parkByApp[appID], id)
		}
	}
	// runningByApp (PR-C, issue #462): per-app RUNNING count for the
	// min_floor_already outcome. We track this so the `keep` branch
	// can distinguish "signal said keep" (running > floor+1) from
	// "running already at the floor" (running == floor) and emit the
	// more-informative outcome label.
	runningByApp := map[string]int{}
	for _, s := range snapshot {
		if s.State != state.StateRunning {
			continue
		}
		runningByApp[s.AppID]++
	}
	// floorByApp (PR-C, issue #462 + issue #557 / ADR-071, code
	// review #725 finding F3): per-app MinInstances for the
	// min_floor_already comparison. Sourced from
	// max(app.EffectiveMinInstances(), max(ins.MinInstances)
	// across this app's instances in the snapshot) — the
	// snapshot rows already carry the post-enrichment
	// MinInstances value (max of app + per-deployment floor,
	// stamped at runReaper's snapshot walk) so a max across
	// the app's instances collapses to the same number the
	// biller charges for (pkg/meter/sampler.go:470-485) and
	// that ReapIdle / ReapAggressive consult via
	// ins.MinInstances. The previous shape used
	// a.EffectiveMinInstances() alone, which under-reports
	// when a customer sets a per-deployment floor via
	// ScalingPolicy — the metric would emit
	// schedd_scale_down_total{outcome="keep"} on a
	// deployment that's actually held at the per-deployment
	// floor, fooling operators reading the dashboard.
	floorByApp := map[string]int{}
	for _, a := range apps {
		floorByApp[a.ID] = a.EffectiveMinInstances()
	}
	for _, s := range snapshot {
		if floorByApp[s.AppID] < s.MinInstances {
			floorByApp[s.AppID] = s.MinInstances
		}
	}
	// For each considered app, emit either `park` (≥ 1 instance
	// parked), `min_floor_already` (running already at the floor
	// and no signal-driven park), or `keep` (signal said keep and
	// we have headroom). The metric counts one decision per app per
	// tick.
	cap := l.reaperParkCap
	if cap <= 0 {
		cap = MaxParksPerTickPerApp
	}
	for appID := range consideredAppIDs {
		ids := parkByApp[appID]
		if len(ids) == 0 {
			// PR-C (issue #462): distinguish the
			// "running already at the floor" case from
			// the plain "keep" case so the dashboard can
			// render "why didn't this scale down?" with
			// a more informative label. We only emit
			// min_floor_already when the customer has
			// explicitly set MinInstances > 0 (no point
			// calling out a floor of 0).
			if floorByApp[appID] > 0 && runningByApp[appID] <= floorByApp[appID] {
				l.ops.ObserveScaleDown(appID, "min_floor_already")
				continue
			}
			l.ops.ObserveScaleDown(appID, "keep")
			continue
		}
		if len(ids) > cap {
			l.log.Info("reaper: aggressive cap hit",
				"app", appID, "wanted", len(ids), "cap", cap)
			ids = ids[:cap]
		}
		l.ops.ObserveScaleDown(appID, "park")
		l.emitScaleDownAudit(ctx, appID, desiredByApp[appID], ids, now)
		// Issue #557 closure / ADR-072: the
		// `instances.parked_min_instances_released` audit emit
		// used to live here on a `floorByApp[appID] > postPark`
		// predicate, but that branch is structurally
		// unsatisfiable — ReapAggressive's `limit` arithmetic
		// never parks below the floor it was given
		// (`max(floor, desired+1)` floors before any park).
		// The audit now lives in runReaper's ReapIdle branch,
		// keyed on the lastFloorByApp carrier and the
		// post-enrichment app-wide max floor.
		aggressiveParkByEnvironment := map[string]InstanceInfo{}
		for _, id := range ids {
			if err := l.reaperShutdown(ctx, infos, id, true); err != nil {
				if !errors.Is(err, ErrParkActivity) {
					l.log.Warn("reaper: aggressive park", "instance", id, "err", err)
				}
				continue
			}
			// Issue #475: per-tier eviction counter. The
			// aggressive path is the per-app scale-down arm of
			// issue #171 — both 'best_effort' and 'reserved'
			// instances get parked when the rolling-window RPS
			// signal says the customer is over-provisioned, so
			// the metric increments once per parked instance.
			if tier, ok := resolvePriority(infos, id); ok {
				if counter := l.ops.EvictedPriority(tier, "eviction_aggressive"); counter != nil {
					counter.Inc()
				}
			}
			if tier, ok := resolveTenantTier(infos, id); ok {
				if counter := l.ops.EvictionFired(tier, "eviction_aggressive"); counter != nil {
					counter.Inc()
				}
			}
			for _, instance := range snapshot {
				if instance.Instance == id {
					aggressiveParkByEnvironment[reaperEnvironmentKey(instance)] = instance
					break
				}
			}
		}
		// PR-C (issue #462): stamp last_scale_in_at after a
		// successful aggressive park. Best-effort — a stamp failure
		// logs a warning but does not roll back the parks.
		for _, instance := range aggressiveParkByEnvironment {
			l.stampReaperScaleIn(ctx, instance)
		}
	}
}

// inflightDemandReplicas returns how many instances the app's in-flight
// requests need at its per-instance concurrency (the declared
// per_instance_concurrency, else the plan bound; ADR-20261022203523). Scale-in takes
// the larger of this and the rate-derived count. The rates are completions
// (gateway) and request starts (vmmd), and both fall toward zero when an
// overloaded or stalled app stops making progress while its clients wait. On
// production-us a 200-client surge read desired=0 and lost three of its four
// instances while the gateway was asking for more. In-flight requests stay
// high in that state. The gateway's count covers only the local gateway and
// vmmd's covers only forwarded requests, so the larger of the two is still a
// lower bound on demand.
func (l *Loop) inflightDemandReplicas(app state.App, plan api.Plan, vmmdInflight int64, now time.Time) int {
	inflight := vmmdInflight
	if gateway, ok := l.recentLoad.RecentInflight(app.ID, now); ok && gateway > inflight {
		inflight = gateway
	}
	if inflight <= 0 {
		return 0
	}
	perVM := 1
	if limits, ok := api.LimitsFor(plan); ok && limits.ConcurrencyPerVMBound > 0 {
		perVM = effectivePerInstanceConcurrency(app, limits)
	}
	return int((inflight + int64(perVM) - 1) / int64(perVM))
}

// emitScaleDownAudit writes one events row per aggressive scale-
// down decision (issue #171). The row carries the desired
// replica count, observed RPS, target RPS, and the parked IDs so
// operators can reconstruct "why did this scale down?" without
// correlating instances. Best-effort: a failure is logged but
// does not roll back the Park calls (matches the engine's
// transitionWithKind posture on events table errors).
func (l *Loop) emitScaleDownAudit(ctx context.Context, appID string, desired int, parked []string, now time.Time) {
	data, err := json.Marshal(map[string]any{
		"app":     appID,
		"desired": desired,
		"parked":  parked,
		"reason":  "traffic_dropped",
		"now":     now.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		l.log.Warn("reaper: marshal scale-down audit", "err", err)
		return
	}
	subject := appID
	if err := l.engine.Store().AppendEvent(ctx, "schedd", "reaper_scale_down", &subject, data); err != nil {
		l.log.Warn("reaper: scale-down audit write failed", "app", appID, "err", err)
	}
}

// emitFloorReleasedAudit (issue #557 / ADR-071) writes one events
// row per aggressive-park tick where the post-park running count
// drops below the customer's effective min_instances. The semantic
// is "the customer's floor dropped, so we're releasing instances
// the floor would have kept resident". Pre-#557 the reaper silently
// released those; operators couldn't tell whether the bill change
// came from traffic or from a PATCH. Best-effort: a failure is
// logged but does not roll back the Park calls.
func (l *Loop) emitFloorReleasedAudit(ctx context.Context, appID string, floor, postPark int, now time.Time) {
	data, err := json.Marshal(map[string]any{
		"app":       appID,
		"floor":     floor,
		"post_park": postPark,
		"reason":    "min_instances_lowered",
		"now":       now.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		l.log.Warn("reaper: marshal floor-released audit", "err", err)
		return
	}
	subject := appID
	if err := l.engine.Store().AppendEvent(ctx, "schedd", "instances.parked_min_instances_released", &subject, data); err != nil {
		l.log.Warn("reaper: floor-released audit write failed", "app", appID, "err", err)
	}
}

// GatewaySynth is the slice of the gateway-internal RPC the cron
// loop (and Move 1's drain) use to fire a synthetic request through
// gatewayd-internal (so metering + rate-limit apply identically to user
// traffic). Defined as an interface here so the cron loop can be
// tested without a live gateway socket.
//
// SynthesizeRequest is the legacy no-payload path (back-pressure
// probe; deprecated — kept so old callers and tests don't break).
// Invoke is the Move 1 path: it carries an invocation row through
// the wake gate so cron / async / queue-pull / delayed-task traffic
// reaches the runner envelope unchanged.
type GatewaySynth interface {
	SynthesizeRequest(ctx context.Context, appID, method, path string) error
	Invoke(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error)
}

// prewokenGatewaySynth is the optional fast path for the invocation drain.
// Schedd already owns admission and has the live target after engine.Wake;
// implementations can carry that target to gatewayd-internal instead of
// waking the same app a second time. Legacy GatewaySynth implementations
// continue to use Invoke and retain their existing behaviour.
type prewokenGatewaySynth interface {
	InvokeWithWake(ctx context.Context, appID string, inv state.Invocation, wake WakeResult) (state.Invocation, error)
}

// httpGatewaySynth is the production GatewaySynth: an HTTP client
// pointed at gatewayd-internal's internal listener. The transport is chosen
// by the dial target:
//
//   - unix:// — net.Dial("unix", ...) over a unix socket; the host
//     component of the URL is the literal "unix" so http.Client
//     can shape the request line. basePrefix = "http://unix".
//   - tcp://|dns:// — plain http.Client.Do on the address; basePrefix
//     = "http://<addr>" or "https://<addr>" depending on tlsCfg.
//
// basePrefix is host-only (no path) so each method appends its own
// route: SynthesizeRequest → /v1/synthesize, Invoke →
// /v1/invocations:dispatch.
type httpGatewaySynth struct {
	client     *http.Client
	basePrefix string
	log        *slog.Logger
	// appPublicAuthModeLookup (ADR-119) returns the
	// public_auth_mode for the given appID. nil = every app
	// is treated as "open" (no JWT attached on the outbound
	// synth request). Wired by cmd/schedd/main.go via
	// WithAppPublicAuthModeLookup; tests construct directly.
	// The lookup is consulted on EVERY SynthesizeRequest call
	// — the call is rare (cron cadence, not per-request) so a
	// store round-trip is acceptable.
	//
	// Round-2 follow-up: the lookup carries (result, error) so
	// a transient lookup failure degrades to "assume
	// internal_only" (fail-closed) rather than "open"
	// (fail-open). See pkg/sched/configure_internal_svc.go.
	appPublicAuthModeLookup PublicAuthModeLookupFunc
	// mintInternalSvcToken (ADR-119) mints a JWT for outbound
	// Authorization: Bearer headers on synth requests targeting
	// apps whose public_auth_mode='internal_only'. Receives the
	// appID so the JWT can carry an app_id claim (future
	// per-app key-pinning). nil = the gate would 403 every
	// internal_only synth — surfaced as a loud error log so an
	// operator sees the misconfig. Wired by cmd/schedd/main.go
	// via WithMintInternalSvcToken; tests construct directly.
	mintInternalSvcToken func(appID string) (string, error)
}

// DialGatewaySynth opens an HTTP unix-socket client targeting
// gatewayd-internal's internal listener. The client is stateless — the unix
// socket is opened per request by the transport — so dial failures
// surface on the first SynthesizeRequest call.
//
// This is the legacy one-box dial. Multi-box schedd uses
// DialGatewaySynthTarget instead, which accepts a wire.ParseTarget-
// style URL (unix://|tcp://|dns://). The legacy function is kept
// because every test in cron_loop_test.go / drain_test.go uses
// it directly; renaming would be a much larger blast radius than
// this PR can afford.
func DialGatewaySynth(socketPath string, log *slog.Logger) (GatewaySynth, error) {
	if socketPath == "" {
		return nil, errors.New("sched: gateway synth socket path is empty")
	}
	if log == nil {
		log = slog.Default()
	}
	tr := &http.Transport{
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", socketPath)
		},
	}
	c := &http.Client{Transport: tr, Timeout: api.GatewaySynthDispatchTimeout}
	return &httpGatewaySynth{
		client:     c,
		basePrefix: httpUnixBasePrefix,
		log:        log,
	}, nil
}

// DialGatewaySynthTarget opens an HTTP client targeting gatewayd-internal's
// internal listener over a wire.ParseTarget-style URL
// (unix://|tcp://|dns://). Placement scheduler PR / ADR-025 axis 3
// (Q8): in a multi-box deploy, schedd and gatewayd-internal are not on the
// same host, so the unix-socket dial is no longer reachable. The
// TCP path uses TLS when the env wires a TLS config
// (FAAS_GATEWAY_SYNTH_TLS_CA / CERT / KEY; spec §7); the dns path
// delegates resolution to the stdlib. A nil tlsCfg falls through to
// plain HTTP — fine for tailnet-only deployments where the overlay
// is private (PR #120 / ADR-028 §Out of scope explicitly leaves
// tailnet ACLs to operator config).
//
// The baseURL scheme is "http" for tcp+dns (TLS-off) and "https"
// when tlsCfg is set; the unix path always uses "http" because the
// dialer writes bytes directly to the socket.
func DialGatewaySynthTarget(rawTarget string, tlsCfg *tls.Config, log *slog.Logger) (GatewaySynth, error) {
	if rawTarget == "" {
		return nil, errors.New("sched: gateway synth target is empty")
	}
	t, err := wire.ParseTarget(rawTarget)
	if err != nil {
		return nil, fmt.Errorf("sched: gateway synth parse %q: %w", rawTarget, err)
	}
	if log == nil {
		log = slog.Default()
	}
	switch t.Scheme {
	case wire.SchemeUnix:
		tr := &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				return net.Dial("unix", t.Address)
			},
		}
		return &httpGatewaySynth{
			client:     &http.Client{Transport: tr, Timeout: api.GatewaySynthDispatchTimeout},
			basePrefix: httpUnixBasePrefix,
			log:        log,
		}, nil
	case wire.SchemeTCP, wire.SchemeDNS:
		scheme := httpScheme
		if tlsCfg != nil {
			scheme = httpsScheme
		}
		tr := &http.Transport{
			TLSClientConfig: tlsCfg,
			// The gateway answers a dispatch only when the invocation ends.
			// The context-bound client shares this transport, so the header
			// wait must cover the longest dispatch (ADR-1180); the client's
			// Timeout or the call's context bounds every other call.
			ResponseHeaderTimeout: api.AsyncInvocationDispatchMax,
		}
		return &httpGatewaySynth{
			client:     &http.Client{Transport: tr, Timeout: api.GatewaySynthDispatchTimeout},
			basePrefix: scheme + "://" + t.Address,
			log:        log,
		}, nil
	default:
		return nil, fmt.Errorf("sched: gateway synth target scheme %q not supported", t.Scheme)
	}
}

// lookupErrStr renders a lookup error for the warn log. nil
// returns "". audit-redaction invariant companion: the JWT
// token is never included; only the error reason code.
func lookupErrStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// HTTPClientForGatewaySynthTarget (issue #757 / ADR-100, commit #14)
// returns the http.Client + base URL the trigger dispatch tick uses
// to POST batch envelopes at the gateway's
// /v1/invocations:dispatch_batch endpoint.
//
// The cron path uses DialGatewaySynthTarget above (it wraps the
// transport in a GatewaySynth interface and ships cron through the
// legacy handlers). The trigger batch path uses raw http.Client
// because the batch endpoint's contract is plain JSON request /
// per-record JSON response (commits #13); wrapping that in a
// GatewaySynth-shaped interface would force a new method on the
// interface and invalidate every test stub that implements the
// surface (cron_loop_test.go in particular).
//
// target is the same wire.ParseTarget-style URL the cron path uses
// — "unix:///run/faas/gatewayd-internal.sock" for one-box,
// "tcp://host:port" or "dns://gatewayd-internal.service" for
// multi-box (placement scheduler PR / ADR-025 axis 3 Q8). The
// returned baseURL is what dispatch_triggers.go::postBatch
// concatenates with "/v1/invocations:dispatch_batch".
//
// TLS is not supported here (the batch endpoint inherits the
// gateway's own TLS posture — if the unix socket is the dial the
// socket IS the auth; if tcp is the dial the cluster operator
// wires a sidecar). If a future change adds TLS to the batch
// endpoint, thread a *tls.Config through this signature.

// WithAppPublicAuthModeLookup (ADR-119) arms the per-app
// public_auth_mode lookup used by SynthesizeRequest to decide
// whether to attach an Authorization: Bearer JWT (apps whose
// public_auth_mode='internal_only'). Returns the receiver for
// fluent chaining. nil = no lookup (every app treated as
// "open"; synth requests never carry Authorization — safe in
// dev + tests where no app is in internal_only mode).
func (h *httpGatewaySynth) WithAppPublicAuthModeLookup(lookup PublicAuthModeLookupFunc) *httpGatewaySynth {
	h.appPublicAuthModeLookup = lookup
	return h
}

// WithMintInternalSvcToken (ADR-119) arms the JWT minter used
// by SynthesizeRequest when the app is in internal_only mode.
// The minter is responsible for choosing svcName (today: hard-
// coded "schedd"), keypair (today: env-loaded at boot), and
// TTL (today: ≤30s — see plan). Returns the receiver for fluent
// chaining. nil = the gate 403s every internal_only synth and
// the loop logs a loud warning so an operator sees the
// misconfig.
func (h *httpGatewaySynth) WithMintInternalSvcToken(mint func(appID string) (string, error)) *httpGatewaySynth {
	h.mintInternalSvcToken = mint
	return h
}

// triggerClientTimeout is the trigger client's outer bound: the longest
// batch any app's invocations allow (ADR-1180). postBatch sets each call's
// own deadline.
const triggerClientTimeout = api.AsyncInvocationDispatchMax + api.AsyncInvocationLeaseMargin

func HTTPClientForGatewaySynthTarget(target string) (*http.Client, string, error) {
	if target == "" {
		return nil, "", errors.New("sched: gateway synth target is empty")
	}
	t, err := wire.ParseTarget(target)
	if err != nil {
		return nil, "", fmt.Errorf("sched: gateway synth parse %q: %w", target, err)
	}
	switch t.Scheme {
	case wire.SchemeUnix:
		tr := &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				return net.Dial("unix", t.Address)
			},
		}
		return &http.Client{Transport: tr, Timeout: triggerClientTimeout}, httpUnixBasePrefix, nil
	case wire.SchemeTCP, wire.SchemeDNS:
		scheme := httpScheme
		return &http.Client{Timeout: triggerClientTimeout}, scheme + "://" + t.Address, nil
	default:
		return nil, "", fmt.Errorf("sched: gateway synth target scheme %q not supported", t.Scheme)
	}
}

type longDispatchKey struct{}

// withLongDispatch marks an invocation of a long-timeout app (ADR-1180): the
// context's deadline, not the synth client's 30 s, bounds its dispatch.
func withLongDispatch(ctx context.Context) context.Context {
	return context.WithValue(ctx, longDispatchKey{}, true)
}

func isLongDispatch(ctx context.Context) bool {
	long, _ := ctx.Value(longDispatchKey{}).(bool)
	return long
}

// SynthesizeRequest posts {app_id, method, path} to gatewayd-internal's internal
// /v1/synthesize endpoint over the unix socket. The HTTP transport
// (DialContext) handles the dial; this method just shapes the request.
func (h *httpGatewaySynth) SynthesizeRequest(ctx context.Context, appID, method, path string) error {
	body, err := json.Marshal(map[string]string{
		"app_id": appID, "method": method, "path": path,
	})
	if err != nil {
		return fmt.Errorf("sched: synth marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.basePrefix+"/v1/synthesize", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("sched: synth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// ADR-20261103090000: every synth request carries a scheduler token for
	// its app, whatever the app's public auth mode. The gateway refuses a
	// synth request without one, because public traffic reaches the same
	// listener.
	if h.mintInternalSvcToken != nil {
		tok, mErr := h.mintInternalSvcToken(appID)
		if mErr != nil {
			return fmt.Errorf("sched: synth mint: %w", mErr)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	// ADR-119 — attach an Authorization: Bearer JWT when the app
	// is in 'internal_only' mode. Same helper as Invoke + postBatch
	// consult the same per-app mode lookup and mint the same JWT.
	// The mode lookup is nil-safe (nil = every app treated as
	// "open"); the minter is nil-safe (nil + internal_only mode =
	// loud warn + the gate 403s on the receiving end).
	//
	// Fail-closed posture (round-2): a transient lookup
	// failure (Postgres outage, missing appID, etc.) returns
	// err != nil from the lookup. We treat that as "the app
	// is in internal_only mode" — i.e. attach the JWT
	// (fail-closed). The gateway-side gate (synth.go) checks
	// the app's actual mode; if the app is genuinely open,
	// the JWT is harmless (the gate only enforces on
	// internal_only). If the app is genuinely internal_only,
	// the JWT is required. Either way, fail-closed paths.
	if h.appPublicAuthModeLookup != nil {
		if res, lookupErr := h.appPublicAuthModeLookup(ctx, appID); lookupErr != nil || res.Mode == "internal_only" {
			if h.mintInternalSvcToken == nil {
				h.log.Warn("sched: app in internal_only mode (or lookup failed) but no minter wired; gate will 403",
					"app_id", appID, "lookup_err", lookupErrStr(lookupErr))
			} else {
				tok, mErr := h.mintInternalSvcToken(appID)
				if mErr != nil {
					return fmt.Errorf("sched: synth mint: %w", mErr)
				}
				req.Header.Set("Authorization", "Bearer "+tok)
			}
		}
	}
	// issue #517: stamp the per-cron-fire request_id on the
	// synthetic inbound request so gatewayd-internal's middleware picks it
	// up unchanged and the downstream wake timeline logs share
	// the same correlation id. Falls back to a fresh mint when
	// dispatchOneCron didn't set one (defence in depth — direct
	// SynthesizeRequest callers should pass a correlation
	// context, but the helper is robust without one).
	if fields, ok := wire.FromContext(ctx); ok && fields.RequestID != "" {
		req.Header.Set("x-faas-request-id", fields.RequestID)
	} else {
		req.Header.Set("x-faas-request-id", middleware.NewRequestID())
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return fmt.Errorf("sched: synth do: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sched: synth: gateway returned %d", resp.StatusCode)
	}
	return nil
}

// Invoke posts the Move 1 invocation envelope to gatewayd-internal's
// /v1/invocations:dispatch route. The response carries the post-dispatch
// state (dispatched/completed) so the drain can call Store.CompleteInvocation
// with the result blob. Network errors bubble up so the drain can retry.
func (h *httpGatewaySynth) Invoke(ctx context.Context, appID string, inv state.Invocation) (state.Invocation, error) {
	return h.invoke(ctx, appID, inv, nil)
}

// ExecuteStep adapts the gateway invocation envelope to the workflow
// executor seam. Unlike the legacy Invoke method it returns the downstream
// HTTP status, which is required for durable retry classification.
func (h *httpGatewaySynth) ExecuteStep(ctx context.Context, appID, path, method string, headers map[string]string, body []byte, timeout time.Duration) (int, []byte, error) {
	status, body, _, err := h.executeStep(ctx, appID, path, method, headers, body, timeout, "", 0, WorkflowStepIdentity{})
	return status, body, err
}

func (h *httpGatewaySynth) ExecuteWorkflowStep(ctx context.Context, appID string, identity WorkflowStepIdentity, path, method string, headers map[string]string, body []byte, timeout time.Duration, operationID string, generation int64) (int, []byte, error) {
	status, body, _, err := h.ExecuteWorkflowStepWithRetryAfter(ctx, appID, identity, path, method, headers, body, timeout, operationID, generation)
	return status, body, err
}

func (h *httpGatewaySynth) ExecuteWorkflowStepWithRetryAfter(ctx context.Context, appID string, identity WorkflowStepIdentity, path, method string, headers map[string]string, body []byte, timeout time.Duration, operationID string, generation int64) (int, []byte, time.Time, error) {
	if identity.RunID == "" || strings.TrimSpace(headers["X-Faas-Workflow-Run-Id"]) != identity.RunID {
		return 0, nil, time.Time{}, errors.New("sched: workflow run metadata does not match persisted identity")
	}
	if operationID == "" && generation != 0 || operationID != "" && generation < 1 {
		return 0, nil, time.Time{}, errors.New("sched: invalid managed workflow operation context")
	}
	return h.executeStep(ctx, appID, path, method, headers, body, timeout, operationID, generation, identity)
}

func (h *httpGatewaySynth) ExecuteManagedOperationStep(ctx context.Context, appID, path, method string, headers map[string]string, body []byte, timeout time.Duration, operationID string, generation int64) (int, []byte, error) {
	if operationID == "" || generation < 1 {
		return 0, nil, errors.New("sched: invalid managed workflow operation context")
	}
	status, body, _, err := h.executeStep(ctx, appID, path, method, headers, body, timeout, operationID, generation, WorkflowStepIdentity{})
	return status, body, err
}

func (h *httpGatewaySynth) executeStep(ctx context.Context, appID, path, method string, headers map[string]string, body []byte, timeout time.Duration, operationID string, generation int64, identity WorkflowStepIdentity) (int, []byte, time.Time, error) {
	// The step's own timeout (bounded per plan by WorkflowStepMaxTimeout) is
	// the attempt deadline. The shared synth client's fixed Timeout used to
	// cut every step at 30 s whatever it declared (production-us hunt #9,
	// H9-151), so steps use a client bounded only by this context. A step
	// without a timeout keeps that client's limit.
	client := h.client
	if timeout > 0 {
		client = h.contextBoundClient()
	} else if client != nil && client.Timeout > 0 {
		timeout = client.Timeout
		client = h.contextBoundClient()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if identity.DeploymentID != "" {
		// An older gateway understands exact revision selection and either
		// executes that code or rejects it. It cannot silently select latest.
		headers = maps.Clone(headers)
		if headers == nil {
			headers = map[string]string{}
		}
		headers[api.RevisionHeader] = identity.DeploymentID
	}
	headerBytes, err := json.Marshal(headers)
	if err != nil {
		return 0, nil, time.Time{}, fmt.Errorf("sched: workflow headers: %w", err)
	}
	inv := state.Invocation{
		ID:                         "workflow-" + middleware.NewRequestID(),
		AppID:                      appID,
		PlatformTenantID:           identity.PlatformTenantID,
		Source:                     state.InvocationSource("workflow"),
		Method:                     method,
		Path:                       path,
		Headers:                    headerBytes,
		Payload:                    body,
		ManagedOperationID:         operationID,
		ManagedOperationGeneration: generation,
		OperationResultVersion:     boolToProtocolVersion(operationID != ""),
	}
	out, statusCode, err := h.invokeWithStatusUsing(ctx, client, appID, inv, nil)
	if err != nil {
		return 0, nil, time.Time{}, err
	}
	return statusCode, out.Result, api.WorkflowRetryAfter(out.ResponseRetryAfter, time.Now().UTC()), nil
}

// invocationDoError keeps transport detail out of the invocation's
// customer-visible last_error when an attempt simply ran out of time. The
// HTTP client's error names the internal unix-socket URL ("Post
// \"http://unix/v1/invocations:dispatch\": … Client.Timeout exceeded") and
// says nothing about the limit (production-us hunt #9, H9-135). A caller whose
// own context ended keeps the original error.
func invocationDoError(ctx context.Context, err error) error {
	var netErr net.Error
	if ctx.Err() == nil && errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w: the invocation attempt exceeded the %s dispatch limit", ErrDispatchTimeout, api.GatewaySynthDispatchTimeout)
	}
	return fmt.Errorf("sched: invocation do: %w", err)
}

// dispatchProblemSuffix carries a customer-facing problem from a failed
// gateway dispatch into the invocation's last_error, e.g. " (plan_limit_
// concurrency: scale app max_concurrency is 2; 2 already live.)". Plain-text
// bodies are internal and stay out of customer-visible errors.
func dispatchProblemSuffix(resp *http.Response) string {
	if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "application/problem+json") {
		return ""
	}
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&p); err != nil || p.Code == "" {
		return ""
	}
	if p.Detail == "" {
		return " (" + safetext.Ellipsis(p.Code, invocationFailureDetailMaxBytes) + ")"
	}
	return " (" + safetext.Ellipsis(p.Code+": "+p.Detail, invocationFailureDetailMaxBytes) + ")"
}

func boolToProtocolVersion(enabled bool) int {
	if enabled {
		return api.ManagedOperationResultVersion
	}
	return 0
}

// InvokeWithWake is the pre-woken variant used by the unified invocation
// drain. The target is the result of schedd's engine.Wake call, so the
// gateway-internal side can forward directly to the selected instance.
func (h *httpGatewaySynth) InvokeWithWake(ctx context.Context, appID string, inv state.Invocation, wake WakeResult) (state.Invocation, error) {
	return h.invoke(ctx, appID, inv, &wake)
}

func (h *httpGatewaySynth) invoke(ctx context.Context, appID string, inv state.Invocation, wake *WakeResult) (state.Invocation, error) {
	out, statusCode, err := h.invokeWithStatus(ctx, appID, inv, wake)
	if err == nil && out.State == state.InvocationFailed {
		detail := safetext.Ellipsis(strings.TrimSpace(string(out.Result)), invocationFailureDetailMaxBytes)
		if detail == "" {
			detail = http.StatusText(statusCode)
		}
		err = applicationStatusError{status: statusCode,
			err: fmt.Errorf("%w: application returned HTTP %d: %s", ErrPermanentInvoke, statusCode, detail)}
	} else if err == nil && statusCode >= http.StatusInternalServerError {
		// An ordinary 5xx is retryable under the durable invocation contract.
		// Runner-caught exceptions are marked InvocationFailed above and take
		// the permanent branch instead.
		// Keep what the app said: without it a dead-lettered invocation's
		// error_detail read only "retryable HTTP 500" (prod 2026-11-15).
		msg := fmt.Sprintf("application or gateway returned retryable HTTP %d", statusCode)
		if detail := safetext.Ellipsis(strings.TrimSpace(string(out.Result)), invocationFailureDetailMaxBytes); detail != "" {
			msg += ": " + detail
		}
		err = appAnsweredError{err: errors.New(msg)}
	}
	return out, err
}

func (h *httpGatewaySynth) invokeWithStatus(ctx context.Context, appID string, inv state.Invocation, wake *WakeResult) (state.Invocation, int, error) {
	// A long-timeout app's invocation is bounded by its own dispatch
	// deadline, not the client's 30 s (ADR-1180).
	client := h.client
	if isLongDispatch(ctx) {
		client = h.contextBoundClient()
	}
	return h.invokeWithStatusUsing(ctx, client, appID, inv, wake)
}

// contextBoundClient shares the synth transport but drops the client-wide
// Timeout, leaving the request's context as the only deadline.
func (h *httpGatewaySynth) contextBoundClient() *http.Client {
	if h.client == nil {
		return &http.Client{}
	}
	bound := *h.client
	bound.Timeout = 0
	return &bound
}

func (h *httpGatewaySynth) invokeWithStatusUsing(ctx context.Context, client *http.Client, appID string, inv state.Invocation, wake *WakeResult) (state.Invocation, int, error) {
	var headers map[string]string
	if len(inv.Headers) > 0 {
		if err := json.Unmarshal(inv.Headers, &headers); err != nil {
			return inv, 0, fmt.Errorf("sched: invocation headers: %w", err)
		}
	}
	dispatchCtx := pkgtrace.ExtractHeaders(ctx, headers)
	dispatch := map[string]any{
		"platform_tenant_id": inv.PlatformTenantID,
		"account_id":         inv.AccountID,
		"invocation_id":      inv.ID,
		"app_id":             appID,
		"source":             string(inv.Source),
		"method":             inv.Method,
		"path":               inv.Path,
		"headers":            headers,
		"body_b64":           base64.StdEncoding.EncodeToString(inv.Payload),
	}
	if inv.Source == state.InvocationAsyncInvoke || inv.Source == state.InvocationReplay {
		dispatch["invocation_attempt"] = inv.Attempts
		dispatch["invocation_replay_generation"] = inv.ReplayGeneration
		dispatch["invocation_replayed_from"] = inv.ReplayedFromInvocationID
		dispatch["invocation_replay_root"] = inv.ReplayRootInvocationID
	}
	if state.IsCronReplay(inv) {
		dispatch["cron_id"] = *inv.CronID
	}
	if inv.Source == state.InvocationExclusiveOperation {
		if inv.ExclusiveClaim == nil {
			return inv, 0, errors.New("sched: exclusive operation dispatch has no ownership claim")
		}
		dispatch["exclusive_claim"] = inv.ExclusiveClaim
		dispatch["operation_result_version"] = api.ManagedOperationResultVersion
	} else if inv.Source == state.InvocationSource("workflow") && inv.ManagedOperationID != "" {
		dispatch["operation_result_version"] = api.ManagedOperationResultVersion
		dispatch["managed_workflow_operation_id"] = inv.ManagedOperationID
		dispatch["managed_workflow_operation_generation"] = inv.ManagedOperationGeneration
	}
	if wake != nil {
		dispatch["instance_id"] = wake.InstanceID
		dispatch["node_id"] = wake.NodeID
		dispatch["deployment_id"] = wake.DeploymentID
		dispatch["wake_id"] = wake.WakeID
		dispatch["port"] = wake.Port
	}
	if snapshot := trafficrevocation.HandoffValue(ctx); snapshot != "" {
		dispatch["security_snapshot"] = snapshot
	}
	body, err := json.Marshal(dispatch)
	if err != nil {
		return inv, 0, fmt.Errorf("sched: invocation marshal: %w", err)
	}
	url := h.basePrefix + "/v1/invocations:dispatch"
	req, err := http.NewRequestWithContext(dispatchCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return inv, 0, fmt.Errorf("sched: invocation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range pkgtrace.InjectHeaders(dispatchCtx) {
		req.Header.Set(key, value)
	}
	// ADR-20261103090000: every synth request carries a scheduler token for
	// its app, whatever the app's public auth mode. The gateway refuses a
	// synth request without one, because public traffic reaches the same
	// listener.
	if h.mintInternalSvcToken != nil {
		tok, mErr := h.mintInternalSvcToken(appID)
		if mErr != nil {
			return inv, 0, fmt.Errorf("sched: invocation mint: %w", mErr)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	// Durable workflow steps are an authenticated internal delivery
	// surface even when the customer app's public_auth_mode is open. The
	// synth socket is DAC-protected, but the workflow contract also needs a
	// short-lived signed token so gatewayd-internal can distinguish a fresh
	// schedd delivery from a forged or replayed envelope.
	if inv.Source == state.InvocationSource("workflow") || inv.Source == state.InvocationExclusiveOperation {
		if h.mintInternalSvcToken == nil {
			return inv, 0, errors.New("sched: workflow invocation requires internal service token minter")
		}
		tok, mErr := h.mintInternalSvcToken(appID)
		if mErr != nil {
			return inv, 0, fmt.Errorf("sched: workflow invocation mint: %w", mErr)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	// ADR-119 — schedd's move-1 dial is now gated by the same
	// internal_only mode check SynthesizeRequest uses. Without
	// this attachment, a forged schedd (or anything else in the
	// faas group) could invoke an internal_only app via
	// /v1/invocations:dispatch — the gate at synth.go::handleInvocationDispatch
	// would 403 the request, but the cheap-prevention is
	// attaching the JWT here so the gate accepts. Same
	// nil-safe + fail-closed posture as SynthesizeRequest.
	if h.appPublicAuthModeLookup != nil {
		if res, lookupErr := h.appPublicAuthModeLookup(ctx, appID); lookupErr != nil || res.Mode == "internal_only" {
			if h.mintInternalSvcToken == nil {
				h.log.Warn("sched: invoke path: app in internal_only mode (or lookup failed) but no minter wired; gate will 403",
					"app_id", logsanitize.Field(appID), "lookup_err", lookupErrStr(lookupErr))
			} else {
				tok, mErr := h.mintInternalSvcToken(appID)
				if mErr != nil {
					return inv, 0, fmt.Errorf("sched: invocation mint: %w", mErr)
				}
				if req.Header.Get("Authorization") == "" {
					req.Header.Set("Authorization", "Bearer "+tok)
				}
			}
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return inv, 0, invocationDoError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("sched: invocation: gateway returned %d%s", resp.StatusCode, dispatchProblemSuffix(resp))
		if resp.StatusCode >= http.StatusBadRequest && resp.StatusCode < http.StatusInternalServerError {
			err = fmt.Errorf("%w: %w", ErrPermanentInvoke, err)
		} else if resp.StatusCode >= http.StatusInternalServerError {
			err = dispatchRefusedError{err: err}
		}
		return inv, 0, err
	}
	var out struct {
		State       string          `json:"state"`
		Result      json.RawMessage `json:"result"`
		StatusCode  int             `json:"status_code"`
		OutcomeCode string          `json:"outcome_code"`
		RetryAfter  string          `json:"retry_after"`
	}
	responseLimit := int64(gatewayInvocationResponseMaxBytes)
	if inv.ExclusiveClaim != nil || inv.ManagedOperationID != "" || state.InvocationHasOperation(inv) {
		responseLimit = api.MaxExclusiveGatewayResponseBytes
	}
	if err := httpjson.Decode(resp.Body, responseLimit, &out); err != nil {
		if errors.Is(err, httpjson.ErrResponseTooLarge) {
			// The gateway answered 200: the handler ran to completion and
			// only its result is too large to keep. Running it again would
			// repeat its side effects and hit the same bound (gateways that
			// predate the result cap, 2026-11-29 async review).
			return inv, 0, fmt.Errorf("%w: sched: invocation response: %w", ErrPermanentInvoke, err)
		}
		return inv, 0, fmt.Errorf("sched: invocation response: %w", err)
	}
	if out.State != "" {
		inv.State = state.InvocationState(out.State)
	} else {
		inv.State = state.InvocationDispatching
	}
	if len(out.Result) > 0 {
		inv.Result = append(json.RawMessage(nil), out.Result...)
	}
	inv.OutcomeCode = out.OutcomeCode
	inv.ResponseRetryAfter = out.RetryAfter
	if out.StatusCode == 0 {
		out.StatusCode = http.StatusOK
	}
	inv.ResponseStatusCode = out.StatusCode
	return inv, out.StatusCode, nil
}

// runCronTick walks every enabled cron and dispatches any whose
// next-fire boundary has passed. It does NOT compute next-fire from
// robfig itself — the customer's cron.Schedule lives on the crons row
// (Schedule field) and we parse it per-tick. The dispatch path:
//
//  1. Resolve the cron + app, ensure the account isn't suspended.
//  2. Parse the schedule with robfig/cron; if NextFireAt(cursor) is
//     not in the past, skip (cursor: Cron.ScheduleCursor).
//  3. Persist a pending cron invocation. The invocation drain wakes the
//     app and delivers it through gatewayd-internal, so metering + rate
//     limits apply as for user traffic (ADR-20261026201726).
//  4. MarkCronFired + emit NotifyCronFired for the dashboard.

// runJobsDispatchTick is one iteration of the Mega-1 job dispatch
// loop (issue #1184 Workstream A / ADR-099). Wired in pkg/sched/loop.go
// gated by FAAS_JOBS_DISPATCH — when OFF the select arm never fires.
// Errors are logged warn-level and the tick continues on the next
// second; a stuck pgpool is louder while the real vmmd job RPC remains
// the source of truth for boot and exit supervision.
func (l *Loop) runJobsDispatchTick(ctx context.Context) {
	// A cold job boot can take far longer than the 1s tick. Coalesce
	// overlapping ticks in the bounded pool so watchdog, cron and reaper
	// continue to run on the select goroutine. The recurring schedule scan
	// shares this work item so database latency cannot stall the main loop.
	l.submitWork(workJobDispatch, "tick", func() {
		l.runScheduledJobsTick(ctx)
		if err := l.engine.DispatchJobsTick(ctx); err != nil {
			l.log.Warn("schedd: jobs dispatch tick failed", "err", err)
		}
	})
}

// runScheduledJobsTick evaluates recurring job definitions using the same
// cron grammar/timezone parser as app crons. The store atomically advances a
// job's cursor and creates its run, making this safe with multiple schedd
// nodes and across process restarts.
func (l *Loop) runScheduledJobsTick(ctx context.Context) {
	store, ok := l.engine.Store().(state.JobScheduleStore)
	if !ok {
		l.log.Warn("schedd: job schedule store is unavailable")
		return
	}
	jobs, err := store.JobListScheduled(ctx)
	if err != nil {
		l.log.Warn("schedd: list scheduled jobs failed", "err", err)
		return
	}
	now := l.now().UTC()
	for _, job := range jobs {
		if job.Status != "active" || job.Kind != "recurring" || job.CronSchedule == "" {
			continue
		}
		schedule, err := ParseScheduleWithTimezone(job.CronSchedule, job.CronTimezone)
		if err != nil {
			l.log.Error("schedd: invalid persisted job schedule", "job_id", job.ID, "err", err)
			continue
		}
		boundary := job.CreatedAt
		if job.LastScheduledAt != nil {
			boundary = *job.LastScheduledAt
		}
		firstDue := schedule.NextFireAt(boundary)
		if firstDue.After(now) {
			continue
		}
		if l.scheduledJobHeld(ctx, job) {
			continue
		}
		scheduledFor := now
		cursor := job.LastScheduledAt
		if job.SchedulePolicy != nil {
			recordingFailed := false
			due := make([]time.Time, 0, 4)
			for next := firstDue; !next.After(now) && len(due) < 10000; next = schedule.NextFireAt(next) {
				due = append(due, next)
			}
			occurrenceStore, hasOccurrenceStore := l.engine.Store().(state.JobScheduleOccurrenceStore)
			if hasOccurrenceStore && job.SchedulePolicy.MissedRuns == "coalesce_latest" {
				for _, missed := range due[:len(due)-1] {
					_, _, err := occurrenceStore.JobRunCreateScheduledOccurrence(ctx, job.ID, job.CronSchedule,
						job.CronTimezone, cursor, now, state.JobScheduledOccurrenceOptions{
							ScheduledFor: missed, ScheduleRevision: job.ScheduleRevision,
							Disposition: "coalesced", Reason: "an older missed occurrence was coalesced into the latest due occurrence",
						})
					if err != nil {
						l.log.Warn("schedd: record coalesced occurrence failed", "job_id", job.ID, "err", err)
						recordingFailed = true
						break
					}
					cursor = scheduledTimePointer(missed)
				}
			}
			if hasOccurrenceStore && job.SchedulePolicy.MissedRuns == "skip" {
				for _, missed := range due {
					if now.Sub(missed) <= time.Minute {
						continue
					}
					_, _, err := occurrenceStore.JobRunCreateScheduledOccurrence(ctx, job.ID, job.CronSchedule,
						job.CronTimezone, cursor, now, state.JobScheduledOccurrenceOptions{
							ScheduledFor: missed, ScheduleRevision: job.ScheduleRevision,
							Disposition: "missed_deadline", Reason: "occurrence passed while the scheduler was unavailable under missed_runs=skip",
						})
					if err != nil {
						l.log.Warn("schedd: record missed occurrence failed", "job_id", job.ID, "err", err)
						recordingFailed = true
						break
					}
					cursor = scheduledTimePointer(missed)
				}
			}
			if recordingFailed {
				continue
			}
			scheduledFor = due[len(due)-1]
		}
		if job.SchedulePolicy != nil && job.SchedulePolicy.Overlap == "replace" {
			if err := l.stopPriorScheduledRuns(ctx, job); err != nil {
				l.log.Warn("schedd: replacement waits for prior run to stop", "job_id", job.ID, "err", err)
				continue
			}
		}
		if bindingStore, ok := l.engine.Store().(state.ExclusiveTriggerBindingStore); ok {
			binding, bindingErr := bindingStore.ExclusiveTriggerBinding(ctx, job.AccountID, "job_schedule", job.ID)
			switch {
			case bindingErr == nil:
				if binding.JobID != job.ID || binding.AccountID != job.AccountID || binding.AppID != "" {
					l.log.Warn("schedd: managed Job schedule binding does not match Job", "job_id", job.ID)
					continue
				}
				if job.SchedulePolicy != nil && workpolicy.DeadlineMissed(job.SchedulePolicy.Deadline(scheduledFor), now) {
					if occurrenceStore, ok := l.engine.Store().(state.JobScheduleOccurrenceStore); ok {
						_, _, recordErr := occurrenceStore.JobRunCreateScheduledOccurrence(ctx, job.ID, job.CronSchedule,
							job.CronTimezone, cursor, now, state.JobScheduledOccurrenceOptions{
								ScheduledFor: scheduledFor, ScheduleRevision: job.ScheduleRevision,
								Disposition: "missed_deadline", Reason: "start deadline expired before the scheduler could dispatch the occurrence",
							})
						if recordErr != nil {
							l.log.Warn("schedd: record missed managed Job occurrence failed", "job_id", job.ID, "err", recordErr)
						}
					}
					continue
				}
				owners, ok := l.engine.Store().(state.ExclusiveWorkStore)
				if !ok {
					l.log.Warn("schedd: exclusive operation store is unavailable for scheduled Job", "job_id", job.ID)
					continue
				}
				occurrence := firstDue
				if job.SchedulePolicy != nil {
					occurrence = scheduledFor
				}
				request, marshalErr := json.Marshal(exclusiveJobRunWorkRequest{
					Kind: "job_run", TriggerKind: "scheduled", Run: api.CreateJobRunRequest{Tasks: 1},
				})
				if marshalErr != nil {
					l.log.Error("schedd: encode managed scheduled Job request failed", "job_id", job.ID, "err", marshalErr)
					continue
				}
				operation, joined, admitErr := owners.AdmitExclusiveOperation(ctx, state.ExclusiveAdmission{
					AccountID: job.AccountID, JobID: job.ID, PolicyName: binding.PolicyName, Key: binding.Key,
					Request: request, EquivalenceKey: binding.EquivalenceKey,
					IdempotencyKey: exclusiveJobScheduleIdempotencyKey(job.ID, job.CronSchedule, job.CronTimezone, occurrence),
				})
				if l.ops != nil {
					l.ops.ObserveExclusiveOperationAdmission("job_schedule", exclusiveAdmissionOutcome(admitErr, joined, operation.Replayed))
				}
				if errors.Is(admitErr, exclusivework.ErrBusy) {
					if _, advanceErr := store.JobScheduleAdvanceOccurrence(ctx, job.ID, job.CronSchedule, job.CronTimezone, cursor, now); advanceErr != nil {
						l.log.Warn("schedd: advance rejected managed Job schedule occurrence failed", "job_id", job.ID, "err", advanceErr)
					}
					continue
				}
				if admitErr != nil {
					l.log.Warn("schedd: admit managed scheduled Job operation failed", "job_id", job.ID, "err", admitErr)
					continue
				}
				if _, advanceErr := store.JobScheduleAdvanceOccurrence(ctx, job.ID, job.CronSchedule, job.CronTimezone, cursor, now); advanceErr != nil {
					l.log.Warn("schedd: advance managed Job schedule cursor failed", "job_id", job.ID, "operation_id", operation.ID, "err", advanceErr)
					continue
				}
				l.log.Info("schedd: scheduled Job operation admitted", "job_id", job.ID, "operation_id", operation.ID, "joined", joined)
				continue
			case errors.Is(bindingErr, state.ErrNotFound):
				// Unbound recurring Jobs preserve their existing direct-run path.
			case bindingErr != nil:
				l.log.Warn("schedd: read managed Job schedule binding failed", "job_id", job.ID, "err", bindingErr)
				continue
			}
		}
		prefixOccurrence := firstDue
		if job.SchedulePolicy != nil {
			prefixOccurrence = scheduledFor
		}
		if l.scheduleJobPrefixRun(ctx, store, job, cursor, now, prefixOccurrence) {
			continue
		}
		var run state.JobRun
		var created bool
		if occurrenceStore, ok := l.engine.Store().(state.JobScheduleOccurrenceStore); ok {
			run, created, err = occurrenceStore.JobRunCreateScheduledOccurrence(ctx, job.ID, job.CronSchedule,
				job.CronTimezone, cursor, now, state.JobScheduledOccurrenceOptions{
					ScheduledFor: scheduledFor, ScheduleRevision: job.ScheduleRevision,
				})
		} else {
			run, created, err = store.JobRunCreateScheduled(ctx, job.ID, job.CronSchedule,
				job.CronTimezone, job.LastScheduledAt, now)
		}
		if err != nil {
			l.log.Warn("schedd: create scheduled job run failed", "job_id", job.ID, "err", err)
			continue
		}
		if !created {
			continue
		}
		l.log.Info("schedd: scheduled job run created", "job_id", job.ID, "run_id", run.ID)
		if l.engine.notif != nil {
			payload, _ := json.Marshal(map[string]string{
				"kind": "run_created", "job_id": job.ID,
				"run_id": run.ID, "account_id": job.AccountID,
			})
			if err := l.engine.notif.Notify(ctx, db.NotifyJobChanged, string(payload)); err != nil {
				l.log.Warn("schedd: notify scheduled job run failed", "job_id", job.ID, "run_id", run.ID, "err", err)
			}
		}
	}
}

func scheduledTimePointer(at time.Time) *time.Time { return &at }

// scheduledJobRunLookback bounds how many of a job's newest runs
// scheduledJobHeld reads for a queued scheduled run.
const scheduledJobRunLookback = 20

// scheduledJobHeld leaves a due recurring job due instead of queueing another
// run (ADR-1162 amendment 2026-11-03). The dispatcher defers the tasks of an
// account at its spend cap or held by a strict budget without failing them,
// so a job firing through the hold queued one run per scheduled time and all
// of them ran when the hold lifted. Left due, the job runs once afterwards,
// as after any time Gregale could not reach it, and its missed_runs policy
// records what it missed. An overlap=allow job also leaves an occurrence due
// while an earlier scheduled run has not started; skip and replace already
// decide against queued runs. A read error is no hold.
func (l *Loop) scheduledJobHeld(ctx context.Context, job state.Job) bool {
	if l.engine.spendCapReached(ctx, job.AccountID) {
		return true
	}
	if job.SchedulePolicy != nil && job.SchedulePolicy.Overlap != "allow" {
		return false
	}
	runs, err := l.engine.Store().JobRunListByJob(ctx, job.ID, scheduledJobRunLookback, 0)
	if err != nil {
		l.log.Warn("schedd: list scheduled job runs failed", "job_id", job.ID, "err", err)
		return false
	}
	for _, run := range runs {
		if run.TriggerKind == "scheduled" && run.AggregateStatus == "queued" {
			return true
		}
	}
	return false
}

// stopPriorScheduledRuns implements overlap=replace. A replacement is only
// admitted after every earlier scheduled run has a terminal receipt and its
// VM stop has been confirmed by vmmd.
func (l *Loop) stopPriorScheduledRuns(ctx context.Context, job state.Job) error {
	runs, err := l.engine.Store().JobRunListByJob(ctx, job.ID, 1000, 0)
	if err != nil {
		return fmt.Errorf("list scheduled runs: %w", err)
	}
	for _, run := range runs {
		if run.TriggerKind != "scheduled" || (run.AggregateStatus != "queued" && run.AggregateStatus != "running") {
			continue
		}
		if _, err := l.engine.CancelJob(ctx, job.AccountID, run.ID); err != nil {
			return fmt.Errorf("cancel prior run %s: %w", run.ID, err)
		}
		if err := l.engine.ReconcileCancelledJobRun(ctx, run.ID); err != nil {
			return fmt.Errorf("confirm prior run %s stopped: %w", run.ID, err)
		}
	}
	return nil
}

// dispatchOperatorIntents drains operator intents on the work pool: a force
// park waits up to 90 s on vmmd and a restart up to 20 s, which held the
// select loop (ADR 20261104091530).
func (l *Loop) dispatchOperatorIntents(ctx context.Context) {
	l.submitWork(workOperatorIntents, "drain", func() { l.drainPendingOperatorIntents(ctx) })
}

// EnforcementDispatch runs one of the stats tick's per-instance actions on
// the work pool (ADR 20261104143005). Wire it to the instance-stats poller.
func (l *Loop) EnforcementDispatch(key string, fn func()) {
	l.submitWork(workInstanceEnforcement, key, fn)
}

// runJobsReaperTick is one iteration of the stuck-job reaper.
// Same gate + warn-and-continue contract as runJobsDispatchTick.
func (l *Loop) runJobsReaperTick(ctx context.Context) {
	if _, err := l.engine.JobReaperTick(ctx); err != nil {
		l.log.Warn("schedd: stuck-job reaper tick failed", "err", err)
	}
}

func (l *Loop) runWorkflowsDispatchTick(ctx context.Context) {
	l.submitWork(workWorkflowSchedules, "tick", func() {
		if err := l.runWorkflowSchedulesTick(ctx); err != nil && l.log != nil {
			l.log.Warn("schedd: workflow schedule tick failed", "error_type", logsanitize.Field(fmt.Sprintf("%T", err)))
		}
	})
	if orch := l.workflowOrch; orch != nil {
		l.submitWork(workWorkflowAgentRuns, "tick", func() {
			if err := orch.DeliverAgentRunEnds(ctx); err != nil && l.log != nil {
				l.log.Warn("schedd: agent step delivery failed", "err", err)
			}
		})
	}
	// The base slots are offered every tick. A further slot is offered only
	// while every lower slot is still busy, so an idle scheduler polls as
	// before and capacity grows by one slot a tick under load (ADR-20261025232118).
	busy := 0
	gate := newWorkflowDueGate(l.engine.Store())
	for slot := range api.WorkflowDispatchSlots {
		if slot >= api.WorkflowDispatchBaseSlots && busy < slot {
			break
		}
		outcome := l.workPool().submit(workWorkflowDispatch, fmt.Sprintf("%d", slot), func() {
			if !gate.open(ctx) {
				return
			}
			orch := l.workflowOrch
			if orch == nil {
				orch = NewWorkflowOrchestrator(l.engine.Store(), nil, l.audit, nil, l.log)
				orch.capabilityAllowed = l.workflowCapabilityAllowed
				orch.agentsAllowed = l.agentsCapabilityAllowed
			}
			if err := orch.DispatchBatch(ctx); err != nil && l.log != nil {
				l.log.Warn("schedd: workflow dispatch tick failed", "err", err)
			}
		})
		if outcome == "coalesced" {
			busy++
		}
	}
	if l.workflowOrch != nil {
		l.workflowOrch.metrics.SetDispatchSlots(busy, api.WorkflowDispatchSlots)
	}
}

// workflowDueGate asks once per dispatch tick whether any workflow run is due.
// Each slot's claim used to ask on its own: with nothing due, every scheduler
// read the same answer once per base slot every second.
type workflowDueGate struct {
	once sync.Once
	read state.WorkflowRunDueReader
	due  bool
}

// newWorkflowDueGate gates on store's due check; a store without one opens
// every slot.
func newWorkflowDueGate(store state.Store) *workflowDueGate {
	read, _ := store.(state.WorkflowRunDueReader)
	return &workflowDueGate{read: read}
}

// open reports whether a slot should try to claim. A failed check opens it,
// leaving the decision to the claim.
func (g *workflowDueGate) open(ctx context.Context) bool {
	if g.read == nil {
		return true
	}
	g.once.Do(func() {
		due, err := g.read.WorkflowRunsDue(ctx)
		g.due = err != nil || due
	})
	return g.due
}

func (l *Loop) dispatchTriggerTick(ctx context.Context) {
	l.submitWork(workTriggerDispatch, "tick", func() { l.runTriggerTick(ctx) })
}

func (l *Loop) dispatchEventFanoutSweep(ctx context.Context) {
	l.submitWork(workEventFanout, "tick", func() {
		l.runEventFanoutSweep(ctx)
		// ADR-20261029012000: a pass that used a whole budget asks for the
		// next one now, instead of waiting for a wake or the safety tick.
		// The pass is still in flight, so this coalesces into one rerun.
		if l.eventFanoutBacklog && ctx.Err() == nil {
			l.dispatchEventFanoutSweep(ctx)
		}
	})
}

func (l *Loop) dispatchWorkflowRetention(ctx context.Context) {
	l.submitWork(workWorkflowRetention, "tick", func() {
		if l.runWorkflowRetention(ctx) && ctx.Err() == nil {
			l.dispatchWorkflowRetention(ctx)
		}
	})
}

func (l *Loop) runWorkflowRetention(ctx context.Context) bool {
	if l.workflowRetention == nil {
		return false
	}
	more, err := l.workflowRetention.sweepOnce(ctx)
	if err != nil {
		if l.log != nil {
			l.log.Warn("workflow retention: sweep failed", "err", err)
		}
		// Keep other full phases progressing, but do not hammer a persistently
		// failing phase on every immediate continuation.
		if more {
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return false
			}
		}
	}
	return more
}

// cronSweepSlice bounds one pass of the cron sweep. A minute with more due
// crons than one pass dispatches continues in further passes. The passes
// once ran on schedd's main loop and the slice was what let heartbeats,
// notifications and the reaper in between; they now run on the work pool
// (cron_sweep, ADR 20261104091530), so a pass no longer holds the loop.
const cronSweepSlice = 10 * time.Second

// runCronTick starts the minute's cron sweep.
func (l *Loop) runCronTick(ctx context.Context) {
	l.cronSweepTried = map[string]struct{}{}
	l.runCronSweep(ctx)
	l.runCronPrewake(ctx)
}

// cronAppBudgetHeld reports an app a compute budget holds. The drain defers
// its runs without spending them, so a cron firing through the hold queued a
// run every scheduled time and all of them were delivered at once when the
// hold lifted (crons audit 2026-11-02). The sweep leaves such a cron due
// instead: it runs once after the hold, as after any time Gregale could not
// reach. A read error is no hold; the drain still defers the run.
//
// A billing subject at its monthly spend cap holds its crons the same way
// (ADR-1162 amendment 2026-11-03): the drain defers their runs, so firing
// through the cap queued one run per scheduled time too.
func (l *Loop) cronAppBudgetHeld(ctx context.Context, app state.App) bool {
	if l.engine.spendCapReached(ctx, l.engine.spendCapSubject(ctx, app)) {
		return true
	}
	err := state.CheckFinancialBudgetAdmissionForScope(ctx, l.engine.Store(), app, "", "", l.engine.financialBudgetNow())
	return errors.Is(err, state.ErrFinancialBudgetHeld)
}

// resumeCronSweep asks the main loop to run another pass of the sweep.
func (l *Loop) resumeCronSweep() {
	select {
	case l.cronResume <- struct{}{}:
	default:
	}
}

// runCronSweep dispatches the due crons the minute's sweep has not tried yet,
// for one slice, and asks for another pass when the slice runs out. A cron
// whose dispatch failed is tried again on the next minute, as before.
func (l *Loop) runCronSweep(ctx context.Context) {
	// The tried set belongs to one minute. A tick and a resume share one
	// coalesced work slot (cron_sweep) where the latest submit wins, so a
	// resume can replace the minute's tick; the pass then starts the new
	// minute itself instead of skipping crons tried the minute before.
	if minute := l.now().Truncate(time.Minute); l.cronSweepTried == nil || !minute.Equal(l.cronSweepMinute) {
		l.cronSweepTried = map[string]struct{}{}
		l.cronSweepMinute = minute
	}
	slice := l.cronSweepSlice
	if slice <= 0 {
		slice = cronSweepSlice
	}
	sliceStart := time.Now()
	started := l.cronMetrics.beginSweep()
	var scanErr error
	defer func() { l.cronMetrics.finishSweep(ctx, started, scanErr) }()
	// Phase 2 / Gate A: only dispatch crons on apps this schedd
	// owns. Without this filter every schedd would fire every
	// cron and the cron_fired_audit row would diverge from
	// actual dispatch (the duplicate-dispatch hazard). Empty
	// owner = legacy single-box (list every cron).
	var crons []state.Cron
	var err error
	store := l.engine.Store()
	if owner := l.engine.OwnerNodeID(); owner != "" {
		crons, err = store.ListOwnedCronsByNodeID(ctx, owner)
	} else {
		crons, err = store.ListEnabledCrons(ctx)
	}
	if err != nil {
		scanErr = err
		l.log.Warn("cron: list", "err", err)
		return
	}
	now := l.now()
	plans := newCronPlanGate(store)
	apps := map[string]state.App{}
	budgetHeld := map[string]bool{}
	for _, c := range crons {
		if _, tried := l.cronSweepTried[c.ID]; tried {
			continue
		}
		if !cronDue(c, now) {
			if len(c.Command) > 0 {
				l.cronMetrics.decision("not_due")
			}
			continue
		}
		app, cached := apps[c.AppID]
		var appErr error
		if !cached {
			if app, appErr = store.AppByID(ctx, c.AppID); appErr == nil {
				apps[c.AppID] = app
			}
		}
		if appErr != nil {
			scanErr = appErr
			if len(c.Command) > 0 {
				l.cronMetrics.decisionError(ctx)
			}
			l.log.Warn("cron: resolve owner", "cron_id", c.ID, "app_id", c.AppID, "err", appErr)
			continue
		}
		if !l.engine.ownsApp(app) {
			if len(c.Command) > 0 {
				l.cronMetrics.decision("not_owned")
			}
			continue
		}
		if !plans.admit(ctx, app, c) {
			if len(c.Command) > 0 {
				l.cronMetrics.decision("plan_limit")
			}
			continue
		}
		// Crons switched off for the account do not fire (dispatchCronLocked);
		// checking before the claim skips its rollback write every minute.
		if !l.engine.appCapabilityAllowed(ctx, app, "crons") {
			continue
		}
		held, checked := budgetHeld[app.ID]
		if !checked {
			held = l.cronAppBudgetHeld(ctx, app)
			budgetHeld[app.ID] = held
		}
		if held {
			continue
		}
		l.cronSweepTried[c.ID] = struct{}{}
		l.dispatchOneCron(ctx, c, now)
		if time.Since(sliceStart) >= slice {
			l.resumeCronSweep()
			return
		}
	}
}

// dispatchOneCron is the per-cron decision tree. Factored out so the
// test surface can drive one cron with a fake clock.
// statusStr renders the ok bool as the literal `cron.fired.status`
// audit payload value. Kept as a tiny helper so the dispatch can use
// a single `if ok { ... }` set without a second branch on the emit
// site.
func statusStr(ok bool) string {
	if ok {
		return "ok"
	}
	return "err"
}

// CronDispatchTrigger labels the source of a cron fire for the audit
// payload. ADR-090: fire-now adds a second trigger value while the
// 60s tick keeps the canonical "schedule" path. The Trigger field
// rides on the audit payload so dashboards can split tick fires from
// operator fires without parsing a different event name.
type CronDispatchTrigger string

const (
	// TriggerSchedule is the canonical 60s tick path. cron.fired
	// audit rows + MarkCronFired side effects are emitted.
	TriggerSchedule CronDispatchTrigger = "schedule"
	// TriggerManual is the fire-now API path. cron.fired.manually
	// audit rows are emitted; MarkCronFired is NOT called so the
	// next scheduled fire still lands at the boundary.
	TriggerManual CronDispatchTrigger = "manual"

	// AuditEventCronFired is the IAM-4 audit event name emitted by
	// the 60s tick path. Const-ified so the goconst lint (3+ literal
	// hits across dispatchCronLocked + its inline audit emit) finds
	// one canonical anchor; downstream audit pipelines should
	// match on this constant rather than the bare string.
	AuditEventCronFired = "cron.fired"
	// AuditEventCronFiredManually is the IAM-4 audit event name for
	// manual fires (POST /v1/crons/{id}/run, ADR-090). Splits from
	// the schedule path so audit-event allowlists can gate on the
	// event name directly without consulting the trigger payload.
	AuditEventCronFiredManually = "cron.fired.manually"
)

// CronRun is the lightweight return shape from a fire-now dispatch.
// apid renders this as a FireCronResponse; the schedd tick path
// ignores it (the tick path's caller is runCronTick, which has no
// audit-response surface).
type CronRun struct {
	InvocationID         string
	InstanceID           string
	ExclusiveOperationID string
	Success              bool
	// Queued reports an HTTP fire persisted for the invocation drain
	// (ADR-20261026201726); its outcome arrives when the drain settles
	// InvocationID.
	Queued bool
}

func (l *Loop) dispatchOneCron(ctx context.Context, c state.Cron, now time.Time) {
	// Store queries filter disabled rows, but keep the guard at the
	// dispatch boundary so a stale row can never fire after disable/delete.
	if !c.Enabled {
		if len(c.Command) > 0 {
			l.cronMetrics.decision("disabled")
		}
		return
	}
	sched, err := ParseScheduleWithTimezone(c.Schedule, c.Timezone)
	if err != nil {
		if len(c.Command) > 0 {
			l.cronMetrics.decision("invalid_schedule")
		}
		l.log.Warn("cron: bad schedule", "cron_id", c.ID, "err", err)
		return
	}
	// Boundary guard: fire iff we've crossed the next-fire boundary
	// since LastFiredAt. robfig's NextFireAt(from) is exclusive — call
	// it with LastFiredAt to get the upcoming boundary; if that boundary
	// is in the future, we already fired in this window. If LastFiredAt
	// is zero, the CreatedAt-based boundary is the first-fire guard so
	// we don't double-fire a cron enabled mid-minute. A later schedule
	// anchor (an edit, an enable, a lifted suspension) moves the boundary
	// so the change neither fires at once nor replays the passed
	// occurrences (ADR-20261026201726).
	boundary := c.ScheduleCursor()
	scheduledFor := sched.NextFireAt(boundary)
	if scheduledFor.After(now) {
		if len(c.Command) > 0 {
			l.cronMetrics.decision("not_due")
		}
		// Already fired in the current window.
		return
	}
	if len(c.Command) == 0 && l.pauseFailingCron(ctx, c) {
		return
	}
	if len(c.Command) > 0 || c.SchedulePolicy != nil {
		due, skipped := cronDueOccurrences(sched, scheduledFor, now, api.CronCatchUpRecordedMax)
		if skipped > 0 {
			l.log.Info("cron: catch-up records only the newest due occurrences",
				"cron_id", c.ID, "recorded", len(due), "not_recorded", skipped)
		}
		if len(c.Command) > 0 {
			l.dispatchScheduledCommandCron(ctx, c, due, now)
			return
		}
		l.dispatchScheduledHTTPCron(ctx, c, due, now)
		return
	}
	if c.SkipIfRunning || (c.SchedulePolicy != nil && c.SchedulePolicy.Overlap != "allow") {
		active, err := l.engine.Store().CountActiveCronInvocations(ctx, c.ID)
		if err != nil {
			l.log.Warn("cron: count active invocations", "cron_id", c.ID, "err", err)
			return
		}
		if active > 0 {
			// Legacy HTTP Cron overlap and policy skip consume the nominal
			// occurrence so a later tick cannot dispatch it again.
			l.log.Debug("cron: skipping overlapping invocation", "cron_id", c.ID, "active", active)
			consumedAt := now
			if c.SchedulePolicy != nil {
				consumedAt = scheduledFor
			}
			if err := l.engine.Store().MarkCronFired(ctx, c.ID, consumedAt); err != nil {
				l.log.Warn("cron: mark skipped fire", "cron_id", c.ID, "err", err)
			}
			return
		}
	}
	if c.SchedulePolicy != nil && workpolicy.DeadlineMissed(c.SchedulePolicy.Deadline(scheduledFor), now) {
		l.log.Info("cron: scheduled occurrence missed its start deadline", "cron_id", c.ID, "scheduled_for", scheduledFor)
		if err := l.engine.Store().MarkCronFired(ctx, c.ID, scheduledFor); err != nil {
			l.log.Warn("cron: mark missed occurrence", "cron_id", c.ID, "err", err)
		}
		return
	}
	if len(c.Command) == 0 {
		app, appErr := l.engine.Store().AppByID(ctx, c.AppID)
		if appErr != nil {
			l.log.Warn("cron: resolve app for exclusive binding", "cron_id", c.ID, "err", appErr)
			return
		}
		_, bound, bindingErr := l.exclusiveCronBinding(ctx, c, app.AccountID)
		if bindingErr != nil {
			l.log.Warn("cron: load exclusive operation binding", "cron_id", c.ID, "err", bindingErr)
			return
		}
		if bound {
			scheduledAt := sched.NextFireAt(boundary)
			run, dispatchErr := l.dispatchExclusiveCron(ctx, c, app.AccountID, TriggerSchedule, scheduledAt, exclusiveCronScheduleIdempotencyKey(c.ID, scheduledAt))
			if dispatchErr != nil && !isExclusiveCronTerminalAdmissionError(dispatchErr) {
				l.log.Warn("cron: admit exclusive operation", "cron_id", c.ID, "err", dispatchErr)
				return
			}
			if err := l.engine.Store().MarkCronFired(ctx, c.ID, now); err != nil {
				l.log.Warn("cron: mark exclusive operation fire", "cron_id", c.ID, "err", err)
			}
			l.emitExclusiveCronFired(ctx, c, app.AccountID, scheduledAt, TriggerSchedule, run.ExclusiveOperationID, dispatchErr)
			return
		}
	}
	firedBoundary := now
	if c.SchedulePolicy != nil {
		firedBoundary = scheduledFor
	}
	// Claim the occurrence before dispatching so two schedds that briefly both
	// own this app (a placement handoff) cannot each fire it. Unlike the modern
	// schedule_policy path, this legacy policy-less path has no per-occurrence
	// row; the compare-and-swap on last_fired_at is the dedup. A store without
	// the claim method keeps the prior dispatch-then-mark behaviour.
	if claimer, ok := l.engine.Store().(state.CronFireClaimStore); ok {
		claimed, err := claimer.ClaimCronFire(ctx, c.ID, c.LastFiredAt, firedBoundary)
		if err != nil {
			l.log.Warn("cron: claim fire", "cron_id", c.ID, "err", err)
			return
		}
		if !claimed {
			// Another schedd advanced the cursor first; it owns this occurrence.
			return
		}
		res, ok := l.dispatchCronLocked(ctx, c, now, TriggerSchedule, firedBoundary)
		_ = res
		if !ok {
			// Dispatch failed after the claim; roll the cursor back so a later
			// tick retries this occurrence instead of silently skipping it.
			if _, rbErr := claimer.ClaimCronFire(ctx, c.ID, firedBoundary, c.LastFiredAt); rbErr != nil {
				l.log.Warn("cron: roll back fire claim", "cron_id", c.ID, "err", rbErr)
			}
		}
		return
	}
	res, ok := l.dispatchCronLocked(ctx, c, now, TriggerSchedule, firedBoundary)
	_ = res
	if !ok {
		return
	}
	if err := l.engine.Store().MarkCronFired(ctx, c.ID, firedBoundary); err != nil {
		l.log.Warn("cron: mark fired", "cron_id", c.ID, "err", err)
	}
}

func (l *Loop) dispatchScheduledHTTPCron(ctx context.Context, c state.Cron, due []time.Time, now time.Time) {
	if len(due) == 0 {
		return
	}
	store := l.engine.Store()
	occurrences, ok := store.(state.ScheduledCronInvocationStore)
	if !ok {
		l.log.Warn("cron: scheduled invocation store is unavailable", "cron_id", c.ID)
		return
	}
	app, err := store.AppByID(ctx, c.AppID)
	if err != nil {
		l.log.Warn("cron: resolve scheduled app", "cron_id", c.ID, "err", err)
		return
	}
	account, err := state.AppResourceAccount(ctx, store, app)
	if err != nil {
		l.log.Warn("cron: resolve scheduled account", "cron_id", c.ID, "err", err)
		return
	}
	if !account.Active() {
		return
	}
	if l.suspendIfNoLiveDeployment(ctx, store, c) {
		return
	}
	expectedLastFiredAt := nonZeroSchedTimePtr(c.LastFiredAt)
	missedRuns := c.SchedulePolicy.MissedRuns
	for _, missed := range due[:len(due)-1] {
		disposition, reason := "missed_deadline", "older due occurrence skipped under missed_runs=skip"
		if missedRuns == "coalesce_latest" {
			disposition, reason = "coalesced", "older due occurrence coalesced into the latest due occurrence"
		}
		_, occurrence, _, recordErr := occurrences.CreateScheduledCronInvocationOccurrence(ctx, c.ID, expectedLastFiredAt, now,
			state.CronScheduledOccurrenceOptions{ScheduledFor: missed, ScheduleRevision: c.ScheduleRevision, Disposition: disposition, Reason: reason}, state.Invocation{})
		if recordErr != nil {
			l.log.Warn("cron: record missed HTTP occurrence", "cron_id", c.ID, "scheduled_for", missed, "err", recordErr)
			return
		}
		if occurrence.ID == "" {
			return
		}
		expectedLastFiredAt = &missed
	}
	scheduledFor := due[len(due)-1]
	requestID := middleware.NewRequestID()
	invokeCtx := wire.WithContext(ctx, wire.CorrelationFields{RequestID: requestID, AppID: c.AppID})
	headers, err := json.Marshal(pkgtrace.MergeHeaderMap(invokeCtx, map[string]string{"x-faas-cron": "true"}))
	if err != nil {
		l.log.Warn("cron: encode scheduled HTTP headers", "cron_id", c.ID, "err", err)
		return
	}
	cronID := c.ID
	// An environment cron's request runs in its environment; the store
	// stamps and checks the environment from the cron row (ADR-20261104120000).
	inv := state.Invocation{
		AppID: c.AppID, AccountID: account.ID, Source: state.InvocationCron,
		Method: "POST", Path: c.Path, CronID: &cronID, Headers: headers,
		DueAt: scheduledFor, ScheduledAt: &scheduledFor, CreatedAt: now,
		DeploymentScope: c.DeploymentScope,
	}
	// Without failure rules a scheduled time is delivered once, as for a
	// plain cron (ADR-20261026201726 amendment 2026-11-02); the queue's plan
	// retry budget redelivered it up to 25 times.
	if c.FailureRules == nil {
		inv.RetryPolicyJSON = cronSingleAttemptRetryPolicy
	}
	invocation, occurrence, created, err := occurrences.CreateScheduledCronInvocationOccurrence(ctx, c.ID, expectedLastFiredAt, now,
		state.CronScheduledOccurrenceOptions{ScheduledFor: scheduledFor, ScheduleRevision: c.ScheduleRevision}, inv)
	if err != nil {
		l.log.Warn("cron: create scheduled HTTP occurrence", "cron_id", c.ID, "err", err)
		return
	}
	if occurrence.ID == "" {
		return
	}
	invocationID := ""
	status := occurrence.Status
	if created {
		invocationID = invocation.ID
		status = "queued"
		l.log.Info("cron: scheduled HTTP invocation queued", "cron_id", c.ID, "occurrence_id", occurrence.ID, "invocation_id", invocation.ID)
	} else {
		l.log.Info("cron: scheduled HTTP occurrence recorded", "cron_id", c.ID, "occurrence_id", occurrence.ID, "status", occurrence.Status)
	}
	if l.audit != nil {
		l.audit.Emit(ctx, AuditEventCronFired, &account.ID, map[string]any{
			"cron_id": c.ID, "app_id": c.AppID, "schedule": c.Schedule,
			"path": c.Path, "invocation_id": invocationID, "instance_id": "",
			"occurrence_id": occurrence.ID, "scheduled_for": scheduledFor.UTC().Format(time.RFC3339Nano),
			"fired_at": now.UTC().Format(time.RFC3339Nano), "status": status,
			"trigger": string(TriggerSchedule),
		})
	}
	payload, _ := json.Marshal(map[string]any{
		"cron_id": c.ID, "app_id": c.AppID, "at": now.UTC().Format(time.RFC3339Nano),
		"request_id": requestID, "occurrence_id": occurrence.ID, "invocation_id": invocationID,
	})
	if err := l.engine.Notifier().Notify(ctx, db.NotifyCronFired, string(payload)); err != nil {
		l.log.Warn("cron: notify scheduled HTTP fire", "cron_id", c.ID, "err", err)
	}
}

func (l *Loop) stopPriorScheduledCronTasks(ctx context.Context, c state.Cron, at time.Time) error {
	store := l.engine.Store()
	tasks, ok := store.(state.AppTaskStore)
	if !ok {
		return errors.New("app task store is unavailable")
	}
	active, err := tasks.CountActiveCronAppTasks(ctx, c.ID)
	if err != nil || active == 0 {
		return err
	}
	before := ""
	for {
		rows, err := tasks.ListCronAppTaskRuns(ctx, c.ID, 200, before)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Status.Terminal() {
				continue
			}
			if _, err := tasks.RequestAppTaskCancellation(ctx, row.AccountID, row.AppID, row.ID, at); err != nil {
				return fmt.Errorf("request cancellation for prior task %s: %w", row.ID, err)
			}
		}
		if len(rows) < 200 {
			break
		}
		before = rows[len(rows)-1].ID
	}
	active, err = tasks.CountActiveCronAppTasks(ctx, c.ID)
	if err != nil {
		return err
	}
	if active > 0 {
		return fmt.Errorf("%w: %d prior task(s) still active for cron %s", state.ErrAppTaskCancellationPending, active, c.ID)
	}
	return nil
}

func (l *Loop) dispatchScheduledCommandCron(ctx context.Context, c state.Cron, due []time.Time, now time.Time) {
	store := l.engine.Store()
	app, err := store.AppByID(ctx, c.AppID)
	if err != nil {
		l.cronMetrics.decisionError(ctx)
		l.log.Warn("cron command: resolve app", "cron_id", c.ID, "err", err)
		return
	}
	account, err := state.AppResourceAccount(ctx, store, app)
	if err != nil {
		l.cronMetrics.decisionError(ctx)
		l.log.Warn("cron command: resolve account", "cron_id", c.ID, "err", err)
		return
	}
	if !account.Active() {
		l.cronMetrics.decision("account_held")
		return
	}
	binding, bound, bindingErr := l.exclusiveCronBinding(ctx, c, account.ID)
	if bindingErr != nil {
		l.cronMetrics.decisionError(ctx)
		l.log.Warn("cron command: load exclusive operation binding", "cron_id", c.ID, "err", bindingErr)
		return
	}
	if !bound && c.SchedulePolicy != nil && c.SchedulePolicy.Overlap == "replace" {
		if err := l.stopPriorScheduledCronTasks(ctx, c, now); err != nil {
			if errors.Is(err, state.ErrAppTaskCancellationPending) {
				l.cronMetrics.decision("replacement_wait")
			} else {
				l.cronMetrics.decisionError(ctx)
			}
			l.log.Debug("cron command: replacement waits for prior task to stop", "cron_id", c.ID, "err", err)
			return
		}
	}
	commandStore, ok := store.(state.AppTaskStore)
	if !ok {
		l.cronMetrics.decision("store_unavailable")
		l.log.Warn("cron command: app task store is unavailable", "cron_id", c.ID)
		return
	}
	if len(due) == 0 {
		return
	}
	expectedLastFiredAt := nonZeroSchedTimePtr(c.LastFiredAt)
	if occurrenceStore, ok := store.(state.ScheduledCronOccurrenceStore); ok {
		missedRuns := "skip"
		if c.SchedulePolicy != nil {
			missedRuns = c.SchedulePolicy.MissedRuns
		}
		for _, missed := range due[:len(due)-1] {
			disposition, reason := "missed_deadline", "older due occurrence skipped under missed_runs=skip"
			if missedRuns == "coalesce_latest" {
				disposition, reason = "coalesced", "older due occurrence coalesced into the latest due occurrence"
			}
			_, occurrence, _, recordErr := occurrenceStore.CreateScheduledCronAppTaskOccurrence(ctx, c.ID, expectedLastFiredAt, now,
				state.CronScheduledOccurrenceOptions{ScheduledFor: missed, ScheduleRevision: c.ScheduleRevision, Disposition: disposition, Reason: reason})
			l.cronMetrics.occurrence(ctx, occurrence, false, recordErr)
			if recordErr != nil {
				l.log.Warn("cron command: record missed occurrence", "cron_id", c.ID, "scheduled_for", missed, "err", recordErr)
				return
			}
			if occurrence.ID == "" {
				return
			}
			expectedLastFiredAt = &missed
		}
		scheduledFor := due[len(due)-1]
		options := state.CronScheduledOccurrenceOptions{ScheduledFor: scheduledFor, ScheduleRevision: c.ScheduleRevision}
		if bound {
			if _, ok := store.(state.ExclusiveWorkStore); !ok {
				l.cronMetrics.decision("store_unavailable")
				l.log.Warn("cron command: exclusive operation store is unavailable", "cron_id", c.ID)
				return
			}
			admission, admissionErr := exclusiveCommandCronAdmission(binding, c, account.ID, exclusiveCommandCronScheduleIdempotencyKey(c.ID, scheduledFor))
			if admissionErr != nil {
				l.cronMetrics.decisionError(ctx)
				l.log.Warn("cron command: encode exclusive operation request", "cron_id", c.ID, "err", admissionErr)
				return
			}
			options.ExclusiveAdmission = &admission
		}
		task, occurrence, created, createErr := occurrenceStore.CreateScheduledCronAppTaskOccurrence(ctx, c.ID, expectedLastFiredAt, now,
			options)
		l.cronMetrics.occurrence(ctx, occurrence, created, createErr)
		if bound && l.ops != nil {
			outcome := "accepted"
			switch {
			case createErr != nil:
				outcome = exclusiveAdmissionOutcome(createErr, false, false)
			case occurrence.Status == "coalesced":
				outcome = "joined"
			case occurrence.Status == "skipped_overlap":
				outcome = "rejected"
			}
			l.ops.ObserveExclusiveOperationAdmission("cron", outcome)
		}
		if errors.Is(createErr, state.ErrAppTaskDeploymentUnavailable) {
			l.suspendCommandCronWithoutDeployment(ctx, c)
			return
		}
		if createErr != nil {
			l.log.Warn("cron command: create scheduled occurrence", "cron_id", c.ID, "err", createErr)
			return
		}
		if occurrence.ID == "" {
			return
		}
		if !created {
			l.log.Info("cron command: scheduled occurrence recorded", "cron_id", c.ID, "occurrence_id", occurrence.ID, "status", occurrence.Status)
			l.emitCommandCronFired(ctx, c, account.ID, now, occurrence.Status, "", TriggerSchedule, occurrence.ExclusiveOperationID)
			return
		}
		if occurrence.ExclusiveOperationID != "" {
			l.log.Info("cron command: managed operation admitted", "cron_id", c.ID,
				"occurrence_id", occurrence.ID, "operation_id", occurrence.ExclusiveOperationID)
			l.emitCommandCronFired(ctx, c, account.ID, now, "ok", "", TriggerSchedule, occurrence.ExclusiveOperationID)
			return
		}
		l.log.Info("cron command: scheduled task queued", "cron_id", c.ID, "occurrence_id", occurrence.ID, "task_id", task.ID, "deployment_id", task.DeploymentID)
		l.emitCommandCronFired(ctx, c, account.ID, now, "ok", task.ID, TriggerSchedule)
		return
	}
	if c.SchedulePolicy != nil && workpolicy.DeadlineMissed(c.SchedulePolicy.Deadline(due[len(due)-1]), now) {
		if err := store.MarkCronFired(ctx, c.ID, due[len(due)-1]); err != nil {
			l.cronMetrics.decisionFailure(ctx, "legacy_error")
			l.log.Warn("cron command: mark missed occurrence", "cron_id", c.ID, "err", err)
		} else {
			l.cronMetrics.decision("legacy_skipped")
		}
		return
	}
	if c.SkipIfRunning || (c.SchedulePolicy != nil && c.SchedulePolicy.Overlap == "skip") {
		active, err := commandStore.CountActiveCronAppTasks(ctx, c.ID)
		if err != nil {
			l.cronMetrics.decisionError(ctx)
			l.log.Warn("cron command: count active tasks", "cron_id", c.ID, "err", err)
			return
		}
		if active > 0 {
			if err := store.MarkCronFired(ctx, c.ID, due[len(due)-1]); err != nil {
				l.cronMetrics.decisionFailure(ctx, "legacy_error")
				l.log.Warn("cron command: mark overlap skip", "cron_id", c.ID, "err", err)
			} else {
				l.cronMetrics.decision("legacy_skipped")
			}
			return
		}
	}
	task, created, err := commandStore.CreateScheduledCronAppTask(ctx, c.ID, expectedLastFiredAt, due[len(due)-1])
	if errors.Is(err, state.ErrAppTaskDeploymentUnavailable) {
		l.cronMetrics.decision("no_live_deployment")
		if suspender, ok := store.(state.CronSuspensionStore); ok {
			count, suspendErr := state.SuspendCronEnvironment(ctx, suspender, c)
			if suspendErr != nil {
				l.log.Warn("cron command: suspend after missing live deployment", "cron_id", c.ID, "err", suspendErr)
			} else if count > 0 {
				l.log.Info("cron command: suspended until app redeploy", "app_id", c.AppID, "count", count)
			}
		}
		return
	}
	if err != nil {
		l.cronMetrics.decisionFailure(ctx, "legacy_error")
		l.log.Warn("cron command: create scheduled task", "cron_id", c.ID, "err", err)
		if markErr := store.MarkCronFired(ctx, c.ID, due[len(due)-1]); markErr != nil {
			l.log.Warn("cron command: consume failed fire", "cron_id", c.ID, "err", markErr)
		}
		l.emitCommandCronFired(ctx, c, account.ID, now, "err", "", TriggerSchedule)
		return
	}
	if !created {
		l.cronMetrics.decision("legacy_stale")
		return
	}
	l.cronMetrics.decision("legacy_queued")
	l.log.Info("cron command: scheduled task queued", "cron_id", c.ID, "task_id", task.ID, "deployment_id", task.DeploymentID)
	l.emitCommandCronFired(ctx, c, account.ID, now, "ok", task.ID, TriggerSchedule)
}

func (l *Loop) suspendCommandCronWithoutDeployment(ctx context.Context, c state.Cron) {
	if suspender, ok := l.engine.Store().(state.CronSuspensionStore); ok {
		count, err := state.SuspendCronEnvironment(ctx, suspender, c)
		if err != nil {
			l.log.Warn("cron command: suspend after missing live deployment", "cron_id", c.ID, "err", err)
		} else if count > 0 {
			l.log.Info("cron command: suspended until app redeploy", "app_id", c.AppID, "count", count)
		}
	}
}

func (l *Loop) emitCommandCronFired(ctx context.Context, c state.Cron, accountID string, firedAt time.Time, outcome, taskID string, trigger CronDispatchTrigger, operationIDs ...string) {
	if l.audit == nil {
		return
	}
	eventName := AuditEventCronFired
	if trigger == TriggerManual {
		eventName = AuditEventCronFiredManually
	}
	payload := map[string]any{
		"cron_id": c.ID, "app_id": c.AppID, "schedule": c.Schedule,
		"task_id": taskID, "invocation_id": "", "instance_id": "",
		"fired_at": firedAt.UTC().Format(time.RFC3339Nano), "status": outcome,
		"trigger": string(trigger),
	}
	if len(operationIDs) > 0 && operationIDs[0] != "" {
		payload["exclusive_operation_id"] = operationIDs[0]
	}
	l.audit.Emit(ctx, eventName, &accountID, payload)
}

func nonZeroSchedTimePtr(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return &value
}

// cronSingleAttemptRetryPolicy keeps a plain HTTP cron fire at one delivery
// attempt now that the invocation drain delivers it (ADR-20261026201726):
// the next schedule boundary is the retry. A cron with failure rules keeps
// the plan retry budget, since a rule may ask for a retry.
var cronSingleAttemptRetryPolicy = json.RawMessage(`{"max_attempts":1}`)

// cronSingleAttempt reports an invocation queued by a plain HTTP cron fire.
func cronSingleAttempt(inv state.Invocation) bool {
	return inv.Source == state.InvocationCron && inv.FailureRules == nil && inv.RetryPolicy().MaxAttempts == 1
}

// dispatchCronLocked is the post-boundary part of the HTTP cron fire path.
// Called by both the 60s tick (trigger=TriggerSchedule) and the
// fire-now API (trigger=TriggerManual). The deferred audit emit is
// the only writer of cron.fired* rows — do not duplicate it. The
// caller decides whether to call MarkCronFired (tick path: yes; fire-now:
// no, because manual fire must not shift next_fire_at).
//
// A fire only persists a pending invocation; the invocation drain wakes the
// app and delivers it (ADR-20261026201726). Waking and invoking here held the
// scheduler loop, and with it heartbeats, the reaper and every other cron on
// the node, for each fire's whole run.
//
// Returns (CronRun, true) once the audit row is emitted, whether or not the
// invocation was queued; CronRun.Queued reports the latter. Returns
// (CronRun{}, false) when the suspended-account or capability guard rejects
// the fire (no audit row, per spec §11 abuse guard).
func (l *Loop) dispatchCronLocked(ctx context.Context, c state.Cron, now time.Time, trigger CronDispatchTrigger, scheduledFor ...time.Time) (CronRun, bool) {
	run, err := l.dispatchCron(ctx, c, now, trigger, scheduledFor...)
	return run, cronOccurrenceSettled(err)
}

// cronOccurrenceSettled reports whether a dispatch outcome consumes the
// occurrence. A queued run, a cron suspended for want of a live deployment and
// an enqueue the store refused for good do. A read or enqueue that failed for
// now leaves it for a later tick: the claim is rolled back instead of the run
// being lost, as a failed enqueue was.
func cronOccurrenceSettled(err error) bool {
	return err == nil || errors.Is(err, ErrNoLiveDeployment) || errors.Is(err, errCronEnqueueRefused)
}

// cronEnqueueRefused reports an enqueue error that a retry cannot fix.
func cronEnqueueRefused(err error) bool {
	return errors.Is(err, state.ErrInvalidArgument) || errors.Is(err, state.ErrInvocationEnvironmentWorkIsolation)
}

// suspendIfNoLiveDeployment suspends the app's crons when it has no live
// deployment: such a cron cannot recover by firing on every boundary.
// MarkDeploymentLive clears the reason after a successful redeploy. Parked
// apps still have a live deployment, so they remain schedulable. Any other
// lookup error leaves the decision to the drain's wake.
func (l *Loop) suspendIfNoLiveDeployment(ctx context.Context, store state.Store, c state.Cron) bool {
	_, liveErr := state.ResolveProductionDeployment(ctx, store, c.AppID)
	if !errors.Is(liveErr, state.ErrNotFound) {
		if liveErr != nil {
			l.log.Warn("cron: verify live deployment", "cron_id", c.ID, "app_id", c.AppID, "err", liveErr)
		}
		return false
	}
	if suspender, ok := store.(state.CronSuspensionStore); ok {
		count, suspendErr := state.SuspendCronEnvironment(ctx, suspender, c)
		if suspendErr != nil {
			l.log.Warn("cron: suspend after missing live deployment", "cron_id", c.ID, "app_id", c.AppID, "err", suspendErr)
		} else if count > 0 {
			l.log.Info("cron: suspended until app redeploy", "app_id", c.AppID, "reason", state.CronSuspendedNoLiveDeployment, "count", count)
		}
	}
	l.log.Warn("cron: no live deployment", "cron_id", c.ID, "app_id", c.AppID)
	return true
}

// dispatchCron queues one HTTP cron run and says why when it did not.
func (l *Loop) dispatchCron(ctx context.Context, c state.Cron, now time.Time, trigger CronDispatchTrigger, scheduledFor ...time.Time) (CronRun, error) {
	dueAt := now
	if len(scheduledFor) > 0 && !scheduledFor[0].IsZero() {
		dueAt = scheduledFor[0].UTC()
	}
	// issue #517: mint a fresh request_id at the cron dispatch
	// boundary so the invocation and the cron.fired notify payload
	// carry the same correlation id the wake timeline logs use.
	requestID := middleware.NewRequestID()
	ctx = wire.WithContext(ctx, wire.CorrelationFields{
		RequestID: requestID,
		AppID:     c.AppID,
	})
	lastFiredAtBefore := c.LastFiredAt
	status := statusStr(false)
	var invocationID string
	store := l.engine.Store()
	app, err := store.AppByID(ctx, c.AppID)
	if err != nil {
		l.log.Warn("cron: app", "cron_id", c.ID, "err", err)
		return CronRun{}, fmt.Errorf("%w: %w", ErrCronRunNotQueued, err)
	}
	acct, err := state.AppResourceAccount(ctx, store, app)
	if err != nil {
		l.log.Warn("cron: account", "cron_id", c.ID, "err", err)
		return CronRun{}, fmt.Errorf("%w: %w", ErrCronRunNotQueued, err)
	}
	if !acct.Active() {
		// Suspended accounts don't get cron traffic (spec §11 abuse
		// guard). NO audit row — the cron was scheduled by a customer
		// who is now suspended.
		return CronRun{}, ErrAccountSuspended
	}
	// ADR-20261023115741: crons switched off for the account do not fire,
	// the same no-fire, no-audit outcome as a suspended account.
	if !l.engine.appCapabilityAllowed(ctx, app, "crons") {
		l.log.Debug("cron: capability off; skipped", "cron_id", c.ID, "app_id", app.ID)
		return CronRun{}, ErrCronsNotEnabled
	}
	// Defer the cron.fired emit so every post-guard outcome records a row:
	// status="queued" once the invocation is persisted, "err" otherwise.
	// SOC 2 CC7.2 cares about "the cron was scheduled but failed to fire".
	// ADR-090: the event name and the trigger field split tick fires from
	// operator fires.
	defer func() {
		if l.audit == nil {
			return
		}
		payload := map[string]any{
			"cron_id":       c.ID,
			"app_id":        c.AppID,
			"schedule":      c.Schedule,
			"path":          c.Path,
			"fired_at":      now.UTC().Format(time.RFC3339Nano),
			"status":        status,
			"invocation_id": invocationID,
			"instance_id":   "",
			"trigger":       string(trigger),
		}
		// Omitted on the first fire rather than rendered as the zero time.
		if !lastFiredAtBefore.IsZero() {
			payload["last_fired_at_before"] = lastFiredAtBefore.UTC().Format(time.RFC3339Nano)
		}
		eventName := AuditEventCronFired
		if trigger == TriggerManual {
			eventName = AuditEventCronFiredManually
		}
		l.audit.Emit(ctx, eventName, &acct.ID, payload)
	}()
	if l.suspendIfNoLiveDeployment(ctx, store, c) {
		return CronRun{}, ErrNoLiveDeployment
	}
	// Move 1: the cron row in invocations shows up in /v1/invocations and
	// the meter sees it. cron_id is stamped so the run history joins back
	// to crons.
	cronID := c.ID
	cronHeaders, err := json.Marshal(pkgtrace.MergeHeaderMap(ctx, map[string]string{"x-faas-cron": "true"}))
	if err != nil {
		l.log.Warn("cron: encode trace context", "cron_id", c.ID, "err", err)
		return CronRun{}, fmt.Errorf("%w: %w", ErrCronRunNotQueued, err)
	}
	inv := state.Invocation{
		AppID:        c.AppID,
		AccountID:    acct.ID,
		Source:       state.InvocationCron,
		Method:       "POST",
		Path:         c.Path,
		CronID:       &cronID,
		Headers:      cronHeaders,
		DueAt:        dueAt,
		FailureRules: workpolicy.Clone(c.FailureRules),
		// The store resolves an environment cron's environment from its row.
		DeploymentScope: c.DeploymentScope,
	}
	if c.FailureRules == nil {
		inv.RetryPolicyJSON = cronSingleAttemptRetryPolicy
	}
	enq, err := store.EnqueueInvocation(ctx, inv)
	if err != nil {
		l.log.Warn("cron: enqueue invocation", "cron_id", logsanitize.Field(c.ID), "error_class", dispatchErrorClass(err))
		if cronEnqueueRefused(err) {
			return CronRun{}, fmt.Errorf("%w: %w: %w", ErrCronRunNotQueued, errCronEnqueueRefused, err)
		}
		return CronRun{}, fmt.Errorf("%w: %w", ErrCronRunNotQueued, err)
	}
	status, invocationID = "queued", enq.ID
	payload, _ := json.Marshal(map[string]any{
		"cron_id": c.ID, "app_id": c.AppID, "at": now.UTC().Format(time.RFC3339Nano),
		// issue #517: thread the request_id so a dashboard join from the
		// cron.fired SSE frame back to the wake timeline is one query.
		"request_id": requestID, "invocation_id": enq.ID,
	})
	if err := l.engine.Notifier().Notify(ctx, db.NotifyCronFired, string(payload)); err != nil {
		l.log.Warn("cron: notify cron_fired", "err", err)
	}
	return CronRun{InvocationID: enq.ID, Queued: true}, nil
}

// ErrCronDisabled is the typed error returned by RunCronNow when
// the cron row exists but Enabled=false. apid maps this to a 410
// Gone with stable code `cron_disabled` (pkg/api/errors.go).
var ErrCronDisabled = errors.New("sched: cron disabled")

// ErrAccountSuspended is the typed error returned by RunCronNow
// when the dispatchCronLocked path rejects the fire under the
// suspended-account guard (spec §11 abuse guard). apid maps this
// to a 403 with stable code `account_suspended`. The audit row is
// NOT emitted in this branch (matches the tick path's behaviour).
var ErrAccountSuspended = errors.New("sched: account suspended")

// ErrCronsNotEnabled is returned by RunCronNow when crons are switched off for
// the app's account (ADR-20261023115741).
var ErrCronsNotEnabled = errors.New("sched: crons are not enabled for this account")

// ErrNoLiveDeployment is returned by RunCronNow when the cron's app has no
// live deployment; its crons are suspended until the next deploy.
var ErrNoLiveDeployment = errors.New("sched: the app has no live deployment")

// ErrCronSuspended is returned by RunCronNow for a suspended cron.
var ErrCronSuspended = errors.New("sched: cron suspended")

// ErrCronRunNotQueued is returned by RunCronNow when the run could not be
// queued, usually for a moment (a store read or write failed).
var ErrCronRunNotQueued = errors.New("sched: cron run could not be queued")

// errCronEnqueueRefused marks an enqueue the store refused for good.
var errCronEnqueueRefused = errors.New("sched: cron run refused by the store")

// ErrNoCapacity is the typed error returned by RunCronNow when the
// dispatch path cannot produce a wake (no RAM headroom, no
// eligible runner, etc.). apid maps this to a 503 with the
// existing capacity error shape.
var ErrNoCapacity = errors.New("sched: no dispatch capacity")

// RunCronNow fires a cron immediately, bypassing the due-time boundary
// guard. The cron must be Enabled and the account must be Active; the
// caller (apid's fireCronNow) is responsible for the IDOR-safe ownership
// check. An HTTP cron returns a CronRun with Queued set once its
// invocation is persisted for the drain (ADR-20261026201726); errors
// bubble up only for the wire-shape rejections. MarkCronFired is
// NOT called: a manual fire must not shift next_fire_at — that stays
// owned by the 60s tick path. The audit event is cron.fired.manually
// (vs. cron.fired for the tick path) and the payload carries the same
// fields plus trigger="manual".
func (l *Loop) RunCronNow(ctx context.Context, cronID, accountID string) (CronRun, error) {
	return l.runCronNowWithRequestID(ctx, cronID, accountID, middleware.NewRequestID())
}

func (l *Loop) runCronNowWithRequestID(ctx context.Context, cronID, accountID, requestID string) (CronRun, error) {
	c, err := l.engine.Store().CronByID(ctx, cronID)
	if err != nil {
		return CronRun{}, err
	}
	if !c.Enabled {
		return CronRun{}, ErrCronDisabled
	}
	if c.SuspendedReason != "" {
		return CronRun{}, fmt.Errorf("%w: %s", ErrCronSuspended, c.SuspendedReason)
	}
	now := l.now()
	if len(c.Command) == 0 {
		app, appErr := l.engine.Store().AppByID(ctx, c.AppID)
		if appErr != nil || app.AccountID != accountID {
			return CronRun{}, state.ErrNotFound
		}
		_, bound, bindingErr := l.exclusiveCronBinding(ctx, c, accountID)
		if bindingErr != nil {
			return CronRun{}, bindingErr
		}
		if bound {
			run, dispatchErr := l.dispatchExclusiveCron(ctx, c, accountID, TriggerManual, now, exclusiveCronManualIdempotencyKey(requestID))
			l.emitExclusiveCronFired(ctx, c, accountID, now, TriggerManual, run.ExclusiveOperationID, dispatchErr)
			return run, dispatchErr
		}
	}
	run, err := l.dispatchCron(ctx, c, now, TriggerManual)
	if err != nil {
		// processFireNowRequest tells the requester which: a suspended
		// owner, crons switched off, no live deployment, or a run that
		// could not be queued.
		return CronRun{}, err
	}
	// processFireNowRequest maps Queued to a running request that the
	// invocation's terminal state settles; a fire the audit row recorded
	// as status="err" comes back with Queued unset.
	return run, nil
}

// reservationEvictions is RAM-pressure eviction under reservation admission
// (spec §4.3): each node in the snapshot evicts above 80% of its own admission
// ceiling. Under measured admission it returns nothing. Reservations there may
// reach twice the ceiling by design (ADR-909), and evictForMeasuredMemory owns
// pressure eviction from the node's measured memory.
func reservationEvictions(ledger *NodeLedger, now time.Time, snapshot []InstanceInfo) []string {
	if ledger.MeasuredAdmissionEnabled() {
		return nil
	}
	reserved, ceiling := map[string]int{}, map[string]int{}
	for _, in := range snapshot {
		if _, seen := reserved[in.NodeID]; seen {
			continue
		}
		reserved[in.NodeID] = ledger.ResidentRAMForNode(in.NodeID)
		ceiling[in.NodeID] = ledger.CeilingForNode(in.NodeID)
	}
	return SelectNodeEvictions(now, snapshot, reserved, ceiling)
}

// evictForMeasuredMemory evicts on nodes whose measured memory exceeds their
// ceiling (ADR-909). It runs only under measured admission: otherwise each
// VM's memory.max keeps a node's memory under its reservations. A node
// without a fresh vmmd capacity report or published node report is skipped.
func (l *Loop) evictForMeasuredMemory(ctx context.Context, snapshot []InstanceInfo, activity map[string]InstanceActivity, now time.Time) {
	ledger := l.engine.Ledger()
	if !ledger.MeasuredAdmissionEnabled() {
		return
	}
	used, ceiling := map[string]int{}, map[string]int{}
	for _, in := range snapshot {
		if _, seen := used[in.NodeID]; seen || in.NodeID == "" {
			continue
		}
		// A peer node's vmmd reports only to its own scheduler; its
		// published report carries the same used memory, so this
		// scheduler's instances there are evicted under its pressure too
		// (ADR 20261101091815).
		if report, ok := l.engine.CapacityTable().Lookup(in.NodeID, now); ok {
			used[in.NodeID] = int(report.UsedMB)
		} else if peer, ok := l.engine.PeerNodeMemory(in.NodeID, now); ok && peer.UsedMB != nil {
			used[in.NodeID] = *peer.UsedMB
		} else {
			continue
		}
		ceiling[in.NodeID] = ledger.CeilingForNode(in.NodeID)
	}
	resident := make(map[string]int, len(activity))
	for id, a := range activity {
		resident[id] = a.ResidentMB
	}
	infos := indexInstanceInfos(snapshot)
	for _, id := range SelectMemoryEvictions(now, snapshot, used, ceiling, resident) {
		if err := l.engine.EvictUnderPressure(ctx, id, EvictionReasonMeasuredMemory); err != nil {
			l.log.Warn("reaper: measured memory eviction", "instance", id, "err", err)
			continue
		}
		l.log.Info("reaper: evicted under measured memory pressure", "instance", id)
		if tier, ok := resolveTenantTier(infos, id); ok {
			if counter := l.ops.EvictionFired(tier, "measured_memory"); counter != nil {
				counter.Inc()
			}
		}
	}
}
