// export_test.go exposes unexported identifiers to the external test package
// sched_test (ADR-982). External tests compile as a separate unit from
// the package and its internal tests, so `go test` never holds all of
// sched's tests in one compiler process. Package-level vars are exposed
// as pointers ((*sched.V)) and struct fields as pointer accessors
// ((*x.F())) so tests can read and write them.
//
// When an external test needs another unexported identifier, add it here.

package sched

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/capflags"
	core "github.com/onebox-faas/faas/pkg/datarepair"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/nodereport"
	"github.com/onebox-faas/faas/pkg/runtimeadmission"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Package-level types
type ComposedWaveFixture = composedWaveFixture
type DiscardWriter = discardWriter
type DrainSynth = drainSynth
type ExecutionBackendFunc = executionBackendFunc
type FakeDeadLetterStore = fakeDeadLetterStore
type FakeLogStream = fakeLogStream
type FakeNotifier = fakeNotifier
type FakeVMM = fakeVMM
type FakeWakeVMM = fakeWakeVMM
type FrozenFixture = frozenFixture
type HeartbeatFakeDialer = heartbeatFakeDialer
type KafkaConfig = kafkaConfig
type KafkaSASLConfig = kafkaSASLConfig
type KafkaTLSConfig = kafkaTLSConfig
type NodeCapacityTable = nodeCapacityTable
type NotifyEvent = notifyEvent
type QueueDeliveryClaim = queueDeliveryClaim
type QueuePoller = queuePoller
type ReadCountingStore = readCountingStore
type RealtimeTriggerRecord = realtimeTriggerRecord
type RecordingJobVMM = recordingJobVMM
type RecordingSynth = recordingSynth
type RuntimeConfigDrainReason = runtimeConfigDrainReason
type RuntimeSnapshotVerifierFunc = runtimeSnapshotVerifierFunc
type ScheduleStepExecutor = scheduleStepExecutor
type StoreSettle = storeSettle
type TriggerDispatchRequest = triggerDispatchRequest
type TriggerDispatchResponse = triggerDispatchResponse
type TriggerDispatchResult = triggerDispatchResult
type TriggerHeaderCarrier = triggerHeaderCarrier
type TriggerSource = triggerSource
type WarmHintBroadcaster = warmHintBroadcaster
type WorkPool = workPool

// Package-level consts
const ArchAMD64 = archAMD64
const CapacityPayloadDomain = nodereport.CapacityPayloadDomain
const GatewayDispatchResponseMaxBytes = gatewayDispatchResponseMaxBytes
const PressureParkFreshness = pressureParkFreshness
const RuntimeConfigDrainReasonQuietPeriod = runtimeConfigDrainReasonQuietPeriod
const RuntimeConfigDrainReasonRequestsActive = runtimeConfigDrainReasonRequestsActive
const RuntimeConfigDrainReasonTelemetryMissing = runtimeConfigDrainReasonTelemetryMissing
const RuntimeSnapshotStorageNamespace = runtimeSnapshotStorageNamespace
const TriggerReasonBrokerError = triggerReasonBrokerError
const TriggerReasonExclusiveOperationRejected = triggerReasonExclusiveOperationRejected
const TriggerReasonMaxAttempts = triggerReasonMaxAttempts
const TriggerReasonPoisonRecord = triggerReasonPoisonRecord
const WakeTierColdBootFallback = wakeTierColdBootFallback
const WakeTierInit = wakeTierInit
const MaxDuePagesPerTick = maxDuePagesPerTick
const DueWalkHeadPages = dueWalkHeadPages
const WorkAppReconcile = workAppReconcile
const WorkEventFanout = workEventFanout
const WorkReaper = workReaper

// Package-level vars
var ErrBoom = &errBoom
var ErrNoThawTicket = &errNoThawTicket
var RouterCloseGrace = &routerCloseGrace
var SandboxDrainCheckEvery = &sandboxDrainCheckEvery

// Package-level funcs
var AppTaskFailureStage = appTaskFailureStage

// ADR-20261105120000: plan caps on floors and warm pools saved under a larger plan.
var PlanCappedFloor = planCappedFloor
var WarmPoolTarget = warmPoolTarget
var DeploymentStaticEgressIP = deploymentStaticEgressIP
var AppTaskGRPCCode = appTaskGRPCCode
var AppTaskResultFromResponse = appTaskResultFromResponse
var AppendEnvironmentGitOpsJobServiceBindings = appendEnvironmentGitOpsJobServiceBindings
var AssertRecoveryReplicas = assertRecoveryReplicas
var BuildKafkaDialer = buildKafkaDialer
var BuildKafkaTLSConfig = buildKafkaTLSConfig
var ChoosePlacementWithCPU = choosePlacementWithCPU
var ClassifyServiceReplicas = classifyServiceReplicas
var CompleteClaimedInvocation = completeClaimedInvocation
var CompleteWithRetry = completeWithRetry
var ConfigureExecutionMode = configureExecutionMode
var CountReads = countReads
var CreateGuardedRun = createGuardedRun
var DecodeKafkaConfig = decodeKafkaConfig
var DecodeNATSConfig = decodeNATSConfig
var DecodeOperationResult = decodeOperationResult
var DecodeRedisConfig = decodeRedisConfig
var EnableWarmSnapshot = enableWarmSnapshot
var EnqueueScopedDemand = enqueueScopedDemand
var EnvironmentGitOpsJobBindingIntentMatches = environmentGitOpsJobBindingIntentMatches
var EventsForInstance = eventsForInstance
var EventuallyEventsForInstance = eventuallyEventsForInstance
var ExecutionCoordinatorTestConfig = executionCoordinatorTestConfig
var ExecutionModeForApp = executionModeForApp
var QualificationWorkerPushDelivery = qualificationWorkerPushDelivery
var WorkerPushDelivery = (*Engine).workerPushDelivery
var ExerciseApplicationStandardComposedWaves = exerciseApplicationStandardComposedWaves
var ExerciseApplicationStandardOrdinaryWarmMeasuredPromotion = exerciseApplicationStandardOrdinaryWarmMeasuredPromotion
var ExerciseServiceRecoveryRestart = exerciseServiceRecoveryRestart
var ExerciseStandardEnvironmentRefresh = exerciseStandardEnvironmentRefresh
var ExerciseStandardServingRestore = exerciseStandardServingRestore
var ExerciseWorkerRecoveryRestart = exerciseWorkerRecoveryRestart
var FinishProfileCapture = finishProfileCapture
var ExpectTaskCohort = expectTaskCohort
var GetMetricsBody = getMetricsBody
var GuardOrchestrationStores = guardOrchestrationStores
var HealthcheckGRPCFromDep = healthcheckGRPCFromDep
var HealthcheckPathFromDep = healthcheckPathFromDep
var InstStatsTick = instStatsTick
var InstallPollerFactory = installPollerFactory
var IsFleetCapacityRefusal = isFleetCapacityRefusal
var JsonStdUnmarshal = jsonStdUnmarshal
var KafkaSASLMechanism = kafkaSASLMechanism
var KindsOf = kindsOf
var ListServiceReplicas = listServiceReplicas
var LiveCount = liveCount
var DeliverCronInvocations = deliverCronInvocations
var MakeEngine = makeEngine
var MakeLoopForDLQ = makeLoopForDLQ
var MarshalJSON = marshalJSON
var MaxPlanRAMMB = maxPlanRAMMB
var MaxPlanAppLayerMB = maxPlanAppLayerMB
var CaptureBudgetExpired = captureBudgetExpired

// NewSnapshotCaptureTimeoutError is a capture that ran out of budget.
func NewSnapshotCaptureTimeoutError(budget time.Duration, err error) error {
	return &snapshotCaptureTimeoutError{budget: budget, err: err}
}

var NewAppAndCron = newAppAndCron
var NewAppTaskCoordinatorFixture = newAppTaskCoordinatorFixture
var NewBrokerEgressObserver = newBrokerEgressObserver
var NewDrainHarness = newDrainHarness
var NewExecutionCoordinatorFixture = newExecutionCoordinatorFixture
var NewFakeNotify = newFakeNotify
var NewFireNowHarness = newFireNowHarness
var NewFrozenFixture = newFrozenFixture
var NewFrozenFixtureInStore = newFrozenFixtureInStore

// SetStore replaces the store the fixture's engine reads through.
func (r *frozenFixture) SetStore(s state.Store) { r.e.store = s }

var NewMockChecker = newMockChecker
var NewNodeCapacityTable = newNodeCapacityTable
var NewNodePresenceTracker = newNodePresenceTracker
var NewQueuePoller = newQueuePoller
var NewRealtimePoller = newRealtimePoller

type KafkaBrokerOp = kafkaBrokerOp

// NewKafkaPollerWithReader is a kafka poller over reader instead of a
// broker connection.
func NewKafkaPollerWithReader(reader KafkaBrokerOp) TriggerSource {
	return &kafkaPoller{reader: reader, batchMax: 100, inFlight: map[string]kafka.Message{},
		open: map[int]map[int64]bool{}, settled: map[int][]kafka.Message{}}
}

type NATSBroker = natsBroker

// NewNATSBrokerPool is a broker pool that dials with dial instead of
// connecting to NATS.
func NewNATSBrokerPool(dial func(rawURL string) (*NATSBroker, error)) *natsBrokerPool {
	return newNATSBrokerPool(dial, time.Hour)
}

// ForURL acquires rawURL's broker and keeps the reference.
func (p *natsBrokerPool) ForURL(rawURL string) (*NATSBroker, error) {
	broker, _, err := p.acquire(rawURL)
	return broker, err
}

// NewRedisStreamPoller wraps an already connected client, as newRedisPoller
// does after its ping and group creation; the egress dialer refuses the
// loopback address a test server listens on.
func NewRedisStreamPoller(client *redis.Client, stream, group, consumer string) TriggerSource {
	return &redisPoller{client: client, stream: stream, group: group, consumer: consumer, addr: "test",
		batchMax: 100, visibility: 30 * time.Second, inFlight: map[string]string{}}
}

var NewStandardCaptureService = newStandardCaptureService
var NewStandardNativeTestVMM = newStandardNativeTestVMM
var NewWakeCoord = newWakeCoord
var NewWarmHintBroadcaster = newWarmHintBroadcaster
var Node = node
var ObservationTask = observationTask
var OOMFailsDeployment = oomFailsDeployment
var OutcomeFromProtocolResult = outcomeFromProtocolResult
var ParentBaseKeyAliases = storagekey.ParentBaseAliases
var ParseJSONHeaders = parseJSONHeaders
var ParseJSONMetadata = parseJSONMetadata
var ParseSnapKey = parseSnapKey
var PrepareStandardAdmittedRuntime = prepareStandardAdmittedRuntime
var PreviousServiceDeployment = previousServiceDeployment
var PrimeObservationCandidate = primeObservationCandidate
var PrimeObservationInstance = primeObservationInstance
var PrimeRunPlusFrameworkReady = primeRunPlusFrameworkReady
var PrimeStartupExtension = primeStartupExtension
var ProfileCaptureOutcomeOf = profileCaptureOutcome
var ProfileCaptureResultLabel = profileCaptureResultLabel
var QuietEffective = quietEffective
var QuietLog = quietLog
var NewWorkPool = newWorkPool
var QuietPauseAfterMS = quietPauseAfterMS

var PauseTierWorkload = pauseTierWorkload

var IdleLadderGuardedPause = idleLadderGuardedPause

var VMInstanceStatFromProto = vmInstanceStatFromProto
var ReadCounterValue = readCounterValue
var ReadGatewayDispatchResponse = readGatewayDispatchResponse
var ReaperAbortedCanary = reaperAbortedCanary
var RequireWorkerBlocker = requireWorkerBlocker

func ResolvePriority(snapshot []InstanceInfo, instanceID string) (string, bool) {
	return resolvePriority(indexInstanceInfos(snapshot), instanceID)
}

var RowState = rowState
var RunningInstance = runningInstance
var RunningTransitions = runningTransitions
var RuntimeConfigResident = runtimeConfigResident
var RuntimeEnvironmentAdmissionKey = runtimeEnvironmentAdmissionKey
var RuntimeSnapshotVMStateStorageKey = runtimeSnapshotVMStateStorageKey
var ScaleInCooldownAnchor = scaleInCooldownAnchor
var ScopedWorkerCounter = scopedWorkerCounter
var ScrubCIJobEnv = scrubCIJobEnv
var SeedApp = seedApp
var SeedDrainInvocation = seedDrainInvocation
var SeedJobRun = seedJobRun
var SeedScopedWorker = seedScopedWorker
var SeedStageSnapshotPolicy = seedStageSnapshotPolicy
var SeedTwoNodes = seedTwoNodes
var SeedWorkerScopes = seedWorkerScopes
var SilenceLog = silenceLog
var StageReaperPolicyDeployment = stageReaperPolicyDeployment
var StalledSurgeMirror = stalledSurgeMirror
var StandardNativeTestNodeID = standardNativeTestNodeID
var StartupCPUBoostQuota = startupCPUBoostQuota

var ReserveExecutionCPUBoost = reserveExecutionCPUBoost
var StartupDeadlineForApp = startupDeadlineForApp
var TaskObservationStore = taskObservationStore
var TestLog = testLog
var TriggerDispatchParent = triggerDispatchParent
var TruncateCodeError = truncateCodeError

var JobDispatchResult = jobDispatchResult

// SidecarsForDeploymentOn builds a deployment's sidecar workload specs, as a
// wake does, on an engine over store.
func SidecarsForDeploymentOn(ctx context.Context, store state.Store, dep state.Deployment, accountID string) ([]fcvm.WorkloadSpec, error) {
	e := &Engine{store: store, log: testLog()}
	specs, _, err := e.sidecarsForDeployment(ctx, dep, accountID)
	return specs, err
}

// Dispatch DB-phase tokens (ADR-20261025232118).
func (o *WorkflowOrchestrator) SetDBPhaseSlotsForTest(slots int) {
	o.dbPhase = newWorkflowDBPhase(slots)
}
func (o *WorkflowOrchestrator) EnterDBPhaseForTest(ctx context.Context) (context.Context, func(), error) {
	return o.enterDBPhase(ctx)
}
func (o *WorkflowOrchestrator) ChildDBPhaseForTest(ctx context.Context) (context.Context, func()) {
	return o.childDBPhase(ctx)
}
func OutsideDBPhaseForTest(ctx context.Context, wait func()) { outsideDBPhase(ctx, wait) }

// SetPlatformRetryDelayForTest shortens the wait before retrying a step
// attempt Gregale refused before delivery (ADR-081 amendment 2026-11-02).
func (o *WorkflowOrchestrator) SetPlatformRetryDelayForTest(d time.Duration) {
	o.platformRetryDelay = d
}

var UntilNextMinuteTick = untilNextMinuteTick
var ValidEnvironmentGitOpsJobVariables = validEnvironmentGitOpsJobVariables
var ValidRuntimeSnapshot = validRuntimeSnapshot
var ValidRuntimeSnapshotIdentity = validRuntimeSnapshotIdentity
var ValidRuntimeSnapshotRequest = validRuntimeSnapshotRequest
var WaitFor = waitFor
var WakeEngineWithEvents = wakeEngineWithEvents
var WakeN = wakeN
var WireRenderMetrics = wireRenderMetrics
var WorkerQueueDepthLimit = workerQueueDepthLimit
var WithAppTaskStage = withAppTaskStage
var WithRequestedWakeID = withRequestedWakeID
var WithServiceReplicaPlacementSpread = withServiceReplicaPlacementSpread
var WithWakeEnvironment = withWakeEnvironment
var WorkflowFinalOutput = workflowFinalOutput
var WorkflowJSONEqual = workflowJSONEqual
var WorkflowStepIdempotencyKey = workflowStepIdempotencyKey
var XBaseKey = baseKey
var XEventRoutingOutcome = eventRoutingOutcome
var XDeploymentRuntimePort = deploymentRuntimePort
var XLayerKey = layerKey
var XNewEngine = newEngine
var SeedForkTarget = seedForkTarget
var ReadWakeRPC = readWakeRPC

// XWakeLeaderBudget is the deadline a coordinated wake's leader runs under.
func (e *Engine) XWakeLeaderBudget() time.Duration { return e.wakeLeaderBudget() }

func (e *Engine) XWithPublicAPIURL(app state.App, env []fcvm.APIEnvEntry) []fcvm.APIEnvEntry {
	return e.withPublicAPIURL(app, env)
}

// XSpendCapSubject is the billing subject whose spend cap governs app.
func (e *Engine) XSpendCapSubject(ctx context.Context, app state.App) string {
	return e.spendCapSubject(ctx, app)
}

// XEventFanoutSafetyTick and XRunEventFanoutSweep let the event substrate
// benchmark schedule fanout exactly as Loop.Run does (spec Appendix D V12).
// adr: 647 — the sweep admits independently routed recipients.
const XEventFanoutSafetyTick = eventFanoutSafetyTick

func (l *Loop) XRunEventFanoutSweep(ctx context.Context) { l.runEventFanoutSweep(ctx) }

// XRunTriggerTick runs one trigger tick as the loop's trigger work does.
// adr: 20261027162741 — broker triggers run on lanes of their own.
func (l *Loop) XRunTriggerTick(ctx context.Context) { l.runTriggerTick(ctx) }

// XRunReaper runs one reaper tick.
func (l *Loop) XRunReaper(ctx context.Context) { l.runReaper(ctx) }

// XBrokerLanesHeld is how many broker trigger lanes the account holds.
// adr: 20261101093015 — the lanes are shared between accounts.
func (l *Loop) XBrokerLanesHeld(accountID string) int {
	l.brokerLanes.mu.Lock()
	defer l.brokerLanes.mu.Unlock()
	return l.brokerLanes.held[accountID]
}

// XBrokerTriggerLaneSlots is the node's broker trigger lanes.
const XBrokerTriggerLaneSlots = api.BrokerTriggerDispatchSlotsPerNode

// XNewTriggerRecordRateLimiter returns a record rate limiter on a fake clock.
// adr: 20261101093015 — the per-plan record rate defers, never drops.
func XNewTriggerRecordRateLimiter(now func() time.Time) *TriggerRecordRateLimiter {
	return newTriggerRecordRateLimiter(now)
}

// XWaitDispatches waits for every dispatch the drain started, including those
// that outlived their tick.
// adr: 20261027160930 — a slow dispatch finishes after its tick returns.
func (d *Drain) XWaitDispatches() { d.inline.Wait() }

// XEventRoutingHealthDue is the sweep's routing-health throttle.
// adr: 614 — a node reads routing health at most every 15 s.
func (l *Loop) XEventRoutingHealthDue(now time.Time) bool { return l.eventRoutingHealthDue(now) }

// XRunEventFanoutSweepAt runs the sweep with the loop's clock at now.
// adr: 20261027125625 — held recipients route once their wait has passed.
func (l *Loop) XRunEventFanoutSweepAt(ctx context.Context, now time.Time) {
	l.now = func() time.Time { return now }
	l.runEventFanoutSweep(ctx)
}

// XDispatchExplicitWake is Loop.Run's arm for app_wake and
// runtime_config_restart deliveries.
func (l *Loop) XDispatchExplicitWake(ctx context.Context, n db.Notification) {
	l.dispatchExplicitWake(ctx, n)
}

// XRunEventRecipientSweep runs only the sweep's independent recipient stage.
// adr: 614 — recipients are claimed in batches and unrouted claims released.
func (l *Loop) XRunEventRecipientSweep(ctx context.Context) { l.runEventRecipientSweep(ctx) }

var XNewMemCacheOverageChecker = newMemCacheOverageChecker
var XTestWorkerScopedDemandLifecycle = testWorkerScopedDemandLifecycle

// Members of AppSpec
func (r AppSpec) ToProto() *vmmdpb.AppSpec { return r.toProto() }

// Members of DeploymentCounterWatcher
func (r *DeploymentCounterWatcher) LiveCount() *map[string]int      { return &r.liveCount }
func (r *DeploymentCounterWatcher) Mu() *sync.Mutex                 { return &r.mu }
func (r *DeploymentCounterWatcher) ResyncEvery() *time.Duration     { return &r.resyncEvery }
func (r *DeploymentCounterWatcher) Handle(p0 []byte)                { r.handle(p0) }
func (r *DeploymentCounterWatcher) Resync(p0 context.Context) error { return r.resync(p0) }

// Members of DiskDrift
func (r *DiskDrift) Timeout() *time.Duration { return &r.timeout }

// Members of EgressCircuitBreaker
func (r *EgressCircuitBreaker) Resolve() *EgressResolver { return &r.resolve }

// Members of Drain
func (r *Drain) Engine() **Engine       { return &r.engine }
func (r *Drain) Now() *func() time.Time { return &r.now }

// XObserveWith attaches a metrics registry and rebuilds the account cache
// on the drain's current clock, as the delayed-task metric test does.
func (r *Drain) XObserveWith(ops *wire.OpsMetrics) {
	r.ops = ops
	r.accts = newAcctCache(r.now)
}

// Members of EgressCircuitLoop
func (r *EgressCircuitLoop) Seen() *map[string]time.Time { return &r.seen }

// Members of EgressUpstream
func (r EgressUpstream) Key() string { return r.key() }

// Members of Engine
func (r *Engine) BootBudget() *func(state.State) time.Duration { return &r.bootBudget }
func (r *Engine) DeadNodeSettle() *storeSettle                 { return &r.deadNodeSettle }
func (r *Engine) DefaultLocalNodeID() *string                  { return &r.defaultLocalNodeID }
func (r *Engine) FrozenCompressOne() *func(context.Context, string) string {
	return &r.frozenCompressOne
}
func (r *Engine) FrozenYieldOne() *func(context.Context, string, string) bool {
	return &r.frozenYieldOne
}
func (r *Engine) ParkFrozenToYield(ctx context.Context, id, reason string) bool {
	return r.parkFrozenToYield(ctx, id, reason)
}
func (r *Engine) FrozenFastPath() *atomic.Bool        { return &r.frozenFastPath }
func (r *Engine) Log() **slog.Logger                  { return &r.log }
func (r *Engine) NodePresence() **nodePresenceTracker { return &r.nodePresence }
func (r *Engine) Now() *func() time.Time              { return &r.now }
func (r *Engine) Ops() **wire.OpsMetrics              { return &r.ops }
func (r *Engine) Owners() *ownerCache                 { return &r.owners }
func (r *Engine) WorkerReconcileSubmit() *func(context.Context, string) {
	return &r.workerReconcileSubmit
}
func (r *Engine) ServiceReconcileSubmit() *func(context.Context, string) {
	return &r.serviceReconcileSubmit
}
func (r *Engine) ThawTickets() *frozenTickets         { return &r.thawTickets }
func (r *Engine) Vmm() *RoutedVMM                     { return &r.vmm }
func (r *Engine) WarmAffinity() **WarmAffinity        { return &r.warmAffinity }
func (r *Engine) XCapacityTable() **nodeCapacityTable { return &r.capacityTable }
func (r *Engine) XLedger() **NodeLedger               { return &r.ledger }
func (r *Engine) XOwnerNodeID() *string               { return &r.ownerNodeID }
func (r *Engine) XStore() *state.Store                { return &r.store }
func (r *Engine) AdmitAndDispatchWithOptions(p0 context.Context, p1 string, p2 string, p3 string, p4 string, p5 bool, p6 bool) (WakeResult, error) {
	return r.admitAndDispatchWithOptions(p0, p1, p2, p3, p4, p5, p6)
}
func (r *Engine) AppMustPark(p0 context.Context, p1 state.App, p2 state.Account) bool {
	return r.appMustPark(p0, p1, p2)
}
func (r *Engine) ApplyLiveCapacityMB(p0 context.Context, p1 string) int64 {
	return r.applyLiveCapacityMB(p0, p1)
}
func (r *Engine) AtMinFloorWithNoSignal(p0 *state.App, p1 int) bool {
	return r.atMinFloorWithNoSignal(p0, p1)
}
func (r *Engine) ChoosePlacementLocked(p0 context.Context, p1 Request) (Placement, error) {
	return r.choosePlacementLocked(p0, p1)
}
func (r *Engine) ChooseWakeSnapshot(p0 context.Context, p1 string, p2 string, p3 int, p4 string) wakeSnapshotChoice {
	return r.chooseWakeSnapshot(p0, p1, p2, p3, p4)
}
func (r *Engine) ClaimPressureParkCandidate(p0 string, p1 int, p2 time.Time) (PressureParkCandidate, bool) {
	return r.claimPressureParkCandidate(p0, p1, p2)
}
func (r *Engine) CleanupJobInstance(p0 context.Context, p1 string, p2 string, p3 string) {
	r.cleanupJobInstance(p0, p1, p2, p3)
}
func (r *Engine) ConvergeServiceReplicas(p0 context.Context, p1 string) {
	r.convergeServiceReplicas(p0, p1)
}
func (r *Engine) ConvergeServiceReplicasToTarget(p0 context.Context, p1 string, p2 int, p3 bool) error {
	return r.convergeServiceReplicasToTarget(p0, p1, p2, p3)
}
func (r *Engine) DrainDeploymentInstances(p0 context.Context, p1 string, p2 bool) {
	r.drainDeploymentInstances(p0, p1, p2)
}
func (r *Engine) FailServiceRolloutHandoff(p0 context.Context, p1 string, p2 string, p3 string, p4 []string) {
	r.failServiceRolloutHandoff(p0, p1, p2, p3, p4)
}
func (r *Engine) IsOnScaleOutCooldown(p0 *state.App, p1 int) bool {
	return r.isOnScaleOutCooldown(p0, p1)
}
func (r *Engine) MarkPrimeFailed(p0 context.Context, p1 string, p2 error) {
	r.markPrimeFailed(p0, p1, p2)
}
func (r *Engine) NodeForRoute(p0 string) string { return r.nodeForRoute(p0) }
func (r *Engine) NoteEgressAbuseRecycle(p0 string, p1 time.Time) bool {
	return r.noteEgressAbuseRecycle(p0, p1)
}
func (r *Engine) ParkForCapacity(p0 context.Context, p1 string, p2 string, p3 error) bool {
	return r.parkForCapacity(p0, p1, p2, p3)
}
func (r *Engine) ParkZeroTrafficSibling(p0 context.Context, p1 string, p2 string, p3 bool) bool {
	return r.parkZeroTrafficSibling(p0, p1, p2, p3)
}
func (r *Engine) PressureSweepCounterValue(p0 string) int    { return r.pressureSweepCounterValue(p0) }
func (r *Engine) PrimeColdBootBudget(p0 int32) time.Duration { return r.primeColdBootBudget(p0) }
func (r *Engine) PublishPressureParkCandidates(p0 []PressureParkCandidate, p1 time.Time) {
	r.publishPressureParkCandidates(p0, p1)
}
func (r *Engine) ResolveWakeEnvironment(p0 context.Context, p1 string, p2 *state.App) (wakeEnvironment, error) {
	return r.resolveWakeEnvironment(p0, p1, p2)
}
func (r *Engine) RuntimeConfigStale(p0 context.Context, p1 state.Instance) bool {
	return r.runtimeConfigStale(p0, p1)
}
func (r *Engine) SnapshotPlacementHints(p0 context.Context, p1 string, p2 string) (string, []string, bool) {
	return r.snapshotPlacementHints(p0, p1, p2)
}
func (r *Engine) ThawFromTicketLocked(p0 context.Context, p1 string, p2 string, p3 string, p4 time.Time) (WakeResult, bool) {
	return r.thawFromTicketLocked(p0, p1, p2, p3, p4)
}
func (r *Engine) ThawTicketFor(p0 context.Context, p1 state.Instance, p2 int) (frozenTicket, error) {
	return r.thawTicketFor(p0, p1, p2)
}
func (r *Engine) Transition(p0 context.Context, p1 string, p2 string, p3 state.State) {
	r.transition(p0, p1, p2, p3)
}
func (r *Engine) UpdateServiceRolloutHandoff(p0 context.Context, p1 string, p2 func(*state.ServiceRolloutHandoff)) {
	r.updateServiceRolloutHandoff(p0, p1, p2)
}
func (r *Engine) UsableSnapshotForWake(p0 context.Context, p1 string, p2 string, p3 int, p4 string) (state.Snapshot, bool, string) {
	return r.usableSnapshotForWake(p0, p1, p2, p3, p4)
}
func (r *Engine) WaitForRuntimeConfigInstanceDrain(p0 context.Context, p1 string, p2 string, p3 time.Time) error {
	return r.waitForRuntimeConfigInstanceDrain(p0, p1, p2, p3)
}
func (r *Engine) WakeFanoutFor(p0 context.Context, p1 string) WakeFanout {
	return r.wakeFanoutFor(p0, p1)
}
func (r *Engine) WakeFanoutForApp(p0 context.Context, p1 string, p2 *state.App) WakeFanout {
	return r.wakeFanoutForApp(p0, p1, p2)
}
func (r *Engine) WakeInstanceModeMatchesApp(p0 context.Context, p1 string, p2 state.Instance) bool {
	return r.wakeInstanceModeMatchesApp(p0, p1, p2)
}
func (r *Engine) XOwnsApp(p0 state.App) bool { return r.ownsApp(p0) }

// Members of ForkCoordinator
func (r *ForkCoordinator) Now() *func() time.Time { return &r.now }

// Members of Heartbeat
func (r *Heartbeat) Now() *func() time.Time { return &r.now }

// Members of InstanceDivergenceReconciler
func (r *InstanceDivergenceReconciler) CandidateCount() int { return r.candidateCount() }

// Members of LivenessWindow
func (r *LivenessWindow) Recent(p0 string, p1 time.Time) int { return r.recent(p0, p1) }
func (r *LivenessWindow) RecentOnNode(p0 string, p1 string, p2 time.Time) int {
	return r.recentOnNode(p0, p1, p2)
}

// Members of Loop
func (r *Loop) Engine() **Engine                          { return &r.engine }
func (r *Loop) GatewayBaseURL() *string                   { return &r.gatewayBaseURL }
func (r *Loop) GatewayHTTPClient() **http.Client          { return &r.gatewayHTTPClient }
func (r *Loop) Pool() **pgxpool.Pool                      { return &r.pool }
func (r *Loop) TriggerPollers() *map[string]triggerSource { return &r.triggerPollers }
func (r *Loop) PollerForTrigger(t sqlc.Trigger) (triggerSource, bool, error) {
	return r.pollerForTrigger(context.Background(), t)
}
func (r *Loop) EvictTriggerPollers(enabled []sqlc.Trigger) { r.evictTriggerPollers(enabled) }
func (r *Loop) BeatMain()                                  { r.beatMain() }
func (r *Loop) DispatchOneCron(p0 context.Context, p1 state.Cron, p2 time.Time) {
	r.dispatchOneCron(p0, p1, p2)
}
func (r *Loop) DispatchOneTrigger(p0 context.Context, p1 sqlc.Trigger, p2 storeLike, p3 func(string) api.Plan) error {
	return r.dispatchOneTrigger(p0, p1, p2, p3)
}
func (r *Loop) DispatchReaper(p0 context.Context)              { r.dispatchReaper(p0) }
func (r *Loop) DispatchWorkerRecovery(p0 context.Context)      { r.dispatchWorkerRecovery(p0) }
func (r *Loop) DrainPendingFireNowRequests(p0 context.Context) { r.drainPendingFireNowRequests(p0) }
func (r *Loop) EnrichReaperEnvironmentPolicies(p0 context.Context, p1 []state.App, p2 []InstanceInfo, p3 map[string]int) map[string]int {
	return r.enrichReaperEnvironmentPolicies(p0, p1, p2, p3)
}
func (r *Loop) HandleRuntimeConfigRestart(p0 context.Context, p1 db.Notification) error {
	return r.handleRuntimeConfigRestart(p0, p1)
}
func (r *Loop) ProcessFireNowRequest(p0 context.Context, p1 state.FireNowRequest) {
	r.processFireNowRequest(p0, p1)
}
func (r *Loop) RecoverPrimeCandidate(p0 context.Context, p1 string, p2 time.Time) error {
	return r.recoverPrimeCandidate(p0, p1, p2)
}
func (r *Loop) RunInstanceStats(p0 context.Context)     { r.runInstanceStats(p0) }
func (r *Loop) RunPrimeRecovery(p0 context.Context)     { r.runPrimeRecovery(p0) }
func (r *Loop) RunReaper(p0 context.Context)            { r.runReaper(p0) }
func (r *Loop) RunCronTick(p0 context.Context)          { r.runCronTick(p0) }
func (r *Loop) RunScheduledJobsTick(p0 context.Context) { r.runScheduledJobsTick(p0) }

// DrainEngine is the engine a drain wakes apps through.
func DrainEngine(d *Drain) *Engine { return d.engine }
func (r *Loop) RecordTriggerConsumerHealth(p0 context.Context, p1 storeLike, p2 sqlc.Trigger, p3 PollResult) {
	r.recordTriggerConsumerHealth(p0, p1, p2, p3)
}

// Health returns the consumer health observations the fake recorded.
func (r *fakeDeadLetterStore) Health() []state.TriggerConsumerHealthObservation { return r.health }
func (r *Loop) RunRetention(p0 context.Context)                                 { r.runRetention(p0) }
func (r *Loop) RunScaleUp(p0 context.Context)                                   { r.runScaleUp(p0) }
func (r *Loop) RunServiceRecovery(p0 context.Context)                           { r.runServiceRecovery(p0) }
func (r *Loop) RunWorkflowRetention(p0 context.Context)                         { r.runWorkflowRetention(p0) }
func (r *Loop) DispatchWorkflowRetention(p0 context.Context)                    { r.dispatchWorkflowRetention(p0) }
func (r *Loop) RunWorkflowSchedulesTick(p0 context.Context) error {
	return r.runWorkflowSchedulesTick(p0)
}
func (r *Loop) WaitPrimes() { r.waitPrimes() }

// DrainSupersededDeployment runs one pass of the graceful superseded drain.
func (r *Loop) DrainSupersededDeployment(ctx context.Context, deploymentID string, deadline time.Time) {
	r.drainSupersededDeployment(ctx, deploymentID, deadline)
}

// SetSupersededDrainPoll replaces the busy-instance recheck interval and
// returns the restore.
func SetSupersededDrainPoll(d time.Duration) func() {
	old := supersededDrainPoll
	supersededDrainPoll = d
	return func() { supersededDrainPoll = old }
}
func (r *Loop) WorkPool() *workPool { return r.workPool() }
func (r *Loop) XHandleNotification(p0 context.Context, p1 db.Notification) {
	r.handleNotification(p0, p1)
}

// Members of MemLeaser
func (r *MemLeaser) Now() *func() time.Time { return &r.now }

// Members of NodeAwareFlowCounter
func (r *NodeAwareFlowCounter) Now() *func() time.Time { return &r.now }

// Members of NodeLedger
func (r *NodeLedger) CPUPressured() *func(string, time.Time) bool { return &r.cpuPressured }
func (r *NodeLedger) Entries() *map[string]*reservation           { return &r.entries }
func (r *NodeLedger) Now() *func() time.Time                      { return &r.now }
func (r *NodeLedger) PerApp() *map[string]int                     { return &r.perApp }
func (r *NodeLedger) PerAppEnvironment() *map[string]int          { return &r.perAppEnvironment }
func (r *NodeLedger) Resident() *map[string]*nodeReservation      { return &r.resident }
func (r *NodeLedger) CeilingForNode_locked(p0 string, p1 api.Limits) int {
	return r.ceilingForNode_locked(p0, p1)
}

// Members of PressureRebalancer
func (r *PressureRebalancer) Tick(p0 context.Context) { r.tick(p0) }

// Members of RecoveryRunner
func (r *RecoveryRunner) Store() *state.Store { return &r.store }

// Members of RuntimeSnapshotIdentity
func (r RuntimeSnapshotIdentity) Equal(p0 RuntimeSnapshotIdentity) bool { return r.equal(p0) }

// Members of WakeFanout
func (r WakeFanout) Wants(p0 int, p1 int) bool { return r.wants(p0, p1) }

// Members of WarmAffinity
func (r *WarmAffinity) Ttl() *time.Duration          { return &r.ttl }
func (r *WarmAffinity) SetClock(p0 func() time.Time) { r.setClock(p0) }

// Members of Watchdog
func (r *Watchdog) SweepRuns(p0 context.Context) { r.sweepRuns(p0) }

// Members of WorkflowOrchestrator
func (r *WorkflowOrchestrator) ExecuteWorkflowHandler(p0 context.Context, p1 *state.WorkflowRun, p2 string, p3 string, p4 map[string]string, p5 []byte, p6 time.Duration, p7 string, p8 int64) (int, []byte, error) {
	return r.executeWorkflowHandler(p0, p1, p2, p3, p4, p5, p6, p7, p8)
}

// Members of composedWaveFixture
func (r *composedWaveFixture) Engine() **Engine { return &r.engine }
func (r *composedWaveFixture) Refresh() *func(*testing.T, state.ApplicationStandardRuntimeRefreshRequest) {
	return &r.refresh
}
func (r *composedWaveFixture) Vmm() **composedWaveNativeVMM { return &r.vmm }

// Members of composedWaveNativeVMM
func (r *composedWaveNativeVMM) Identity() *runtimeadmission.Identity { return &r.identity }

// Members of drainSynth
func (r *drainSynth) Calls() *atomic.Int64 { return &r.calls }

// LastPath is the path of the newest delivered invocation.
func (r *drainSynth) LastPath() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastPath
}
func (r *drainSynth) Transient() *atomic.Bool { return &r.transient }
func (r *drainSynth) Refused() *atomic.Bool   { return &r.refused }

// AppStatus makes the fake gateway answer as if the app's own code returned
// that status (ADR-20261031100001).
func (r *drainSynth) AppStatus() *atomic.Int64 { return &r.appStatus }

func (r *drainSynth) AppAnswered() *atomic.Int64 { return &r.appAnswered }

// XHTTPGatewaySynth is the drain's real gateway client pointed at base.
func XHTTPGatewaySynth(client *http.Client, base string) interface {
	InvokeWithWake(context.Context, string, state.Invocation, WakeResult) (state.Invocation, error)
} {
	return &httpGatewaySynth{client: client, basePrefix: base}
}

// XWorkflowGatewaySynth is the gateway transport workflow steps use, with a
// test token minter: workflow dispatches always carry an internal token.
func XWorkflowGatewaySynth(client *http.Client, base string) WorkflowStepExecutor {
	return &httpGatewaySynth{client: client, basePrefix: base,
		mintInternalSvcToken: func(string) (string, error) { return "test-token", nil }}
}

// Members of fakeNotifier
func (r *fakeNotifier) Events() *[]notifyEvent { return &r.events }
func (r *fakeNotifier) Mu() *sync.Mutex        { return &r.mu }
func (r *fakeNotifier) Count(p0 string) int    { return r.count(p0) }

// Members of fakeVMM
// SetPingResult sets what Ping returns for target: err when non-nil, else
// a success carrying bases (ADR-20261022184531).
func (h *heartbeatFakeDialer) SetPingResult(target string, bases []BaseGenerationReadiness, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pingErr == nil {
		h.pingErr = map[string]error{}
	}
	if h.baseGenerations == nil {
		h.baseGenerations = map[string][]BaseGenerationReadiness{}
	}
	h.pingErr[target], h.baseGenerations[target] = err, bases
	if err == nil {
		delete(h.pingErr, target)
	}
}

var EvaluateNodeReadiness = evaluateNodeReadiness

// LiftErr is vmmclient's gRPC error lift (ADR-20261022184531 step 3 adds the
// wake_stage marker).
var LiftErr = liftErr

// NewVMMWakeNotStarted is the error liftErr returns for a pre-start failure.
func NewVMMWakeNotStarted(p *api.Problem) error { return vmmWakeNotStartedError{p} }

func (r *fakeVMM) Characterization() *api.CharacterizationReport {
	return &r.characterization
}
func (r *fakeVMM) ColdBootHook() *func()      { return &r.coldBootHook }
func (r *fakeVMM) ColdBoots() *int            { return &r.coldBoots }
func (r *fakeVMM) DestroyErr() *error         { return &r.destroyErr }
func (r *fakeVMM) Destroys() *int             { return &r.destroys }
func (r *fakeVMM) LastColdBootSpec() *AppSpec { return &r.lastColdBootSpec }

// AckEnvironmentBranchContainment makes cold boots acknowledge a requested
// contained environment branch profile (ADR-20261031193635).
func (r *fakeVMM) AckEnvironmentBranchContainment() { r.branchAck = true }
func (r *fakeVMM) LastColdBootCtx() context.Context { return r.lastColdBootCtx }
func (r *fakeVMM) LastSnapRef() *SnapshotRef        { return &r.lastSnapRef }
func (r *fakeVMM) Mu() *sync.Mutex                  { return &r.mu }
func (r *fakeVMM) Restores() *int                   { return &r.restores }
func (r *fakeVMM) SleepFor() *time.Duration         { return &r.sleepFor }
func (r *fakeVMM) SnapErr() *error                  { return &r.snapErr }
func (r *fakeVMM) SnapErrSequence() *[]error        { return &r.snapErrSequence }

// SnapDeadline is the deadline the last PauseAndSnapshot call carried.
func (r *fakeVMM) SnapDeadline() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapDeadline, r.snapHasDeadline
}

// SetColdBootHook runs h at the start of every CreateColdBoot.
func (r *fakeVMM) SetColdBootHook(h func()) { r.coldBootHook = h }
func (r *fakeVMM) SetSnapshotHook(h func()) { r.snapshotHook = h }
func (r *fakeVMM) Snapshots() *int          { return &r.snapshots }
func (r *fakeVMM) StatsHook() *func(context.Context, string) (*StatsSnapshot, error) {
	return &r.statsHook
}
func (r *fakeVMM) WakeErr() *error           { return &r.wakeErr }
func (r *fakeVMM) BaseScanGrace() *bool      { return &r.baseScanGrace }
func (r *fakeVMM) WarmSnapshotHook() *func() { return &r.warmSnapshotHook }
func (r *fakeVMM) WarmSnapshots() *int       { return &r.warmSnapshots }

// Members of fireNowHarness
func (r *fireNowHarness) DeliverInvocations(p0 context.Context) { r.deliverInvocations(p0) }
func (r *fireNowHarness) Loop() **Loop                          { return &r.loop }
func (r *fireNowHarness) Store() *state.Store                   { return &r.store }
func (r *fireNowHarness) Synth() **recordingSynth               { return &r.synth }

// Members of frozenFakeVMM
func (r *frozenFakeVMM) Thaws() *int { return &r.thaws }

// Members of frozenFixture
func (r *frozenFixture) App() *state.App         { return &r.app }
func (r *frozenFixture) Dep() *state.Deployment  { return &r.dep }
func (r *frozenFixture) E() **Engine             { return &r.e }
func (r *frozenFixture) Ins() *state.Instance    { return &r.ins }
func (r *frozenFixture) Store() **state.MemStore { return &r.store }
func (r *frozenFixture) Vmm() **frozenFakeVMM    { return &r.vmm }

// Members of frozenTickets
func (r *frozenTickets) ByApp() *map[string]map[string]frozenTicket { return &r.byApp }

// Members of memCacheOverageChecker
func (r *memCacheOverageChecker) Now() *func() time.Time { return &r.now }

// Members of memLeaseRecord
func (r *memLeaseRecord) Key() *string     { return &r.key }
func (r *memLeaseRecord) OwnerID() *string { return &r.ownerID }

// Members of nodePresenceObservation
func (r *nodePresenceObservation) Fingerprint() *string { return &r.fingerprint }

// Members of nodePresenceTracker
func (r *nodePresenceTracker) Current(p0 string, p1 string, p2 time.Time) bool {
	return r.current(p0, p1, p2)
}
func (r *nodePresenceTracker) MarkReconciled(p0 string, p1 string) { r.markReconciled(p0, p1) }

// Members of nodeReservation
func (r *nodeReservation) ResidentRAM() *int { return &r.residentRAM }
func (r *nodeReservation) UsedVCPU() *int    { return &r.usedVCPU }

// Members of notifyEvent
func (r *notifyEvent) Channel() *string { return &r.channel }
func (r *notifyEvent) Payload() *string { return &r.payload }

// Members of ownerCache
func (r *ownerCache) Lookup(p0 string) (ownerEntry, bool) { return r.lookup(p0) }

// Members of ownerEntry
func (r *ownerEntry) Generation() *int64                         { return &r.generation }
func (r *ownerEntry) ServesDeployment(p0 string, p1 string) bool { return r.servesDeployment(p0, p1) }

// Members of queuePoller
func (r *queuePoller) ItemsInFlight() *map[string]queueDeliveryClaim { return &r.itemsInFlight }
func (r *queuePoller) DeliveryPoller(p0 []SourceRecord) *queuePoller { return r.deliveryPoller(p0) }
func (r *queuePoller) ReleaseNamedClaims(p0 context.Context, p1 map[string]queueDeliveryClaim, p2 sqlc.Trigger) error {
	return r.releaseNamedClaims(p0, p1, p2)
}

// Members of readCountingStore
func (r *readCountingStore) Reads() map[string]int { return r.reads() }

// Members of recordingJobVMM
func (r *recordingJobVMM) Calls() *int       { return &r.calls }
func (r *recordingJobVMM) Spec() *JobVmmSpec { return &r.spec }

// Members of recordingSynth
func (r *recordingSynth) Calls() *atomic.Int64 { return &r.calls }

// Members of reservation
func (r *reservation) AdmissionMB() *int { return &r.admissionMB }
func (r *reservation) AppID() *string    { return &r.appID }
func (r *reservation) CountsConc() *bool { return &r.countsConc }
func (r *reservation) NodeID() *string   { return &r.nodeID }
func (r *reservation) Vcpu() *int        { return &r.vcpu }

// Members of scheduleStepExecutor
func (r *scheduleStepExecutor) Calls() *int    { return &r.calls }
func (r *scheduleStepExecutor) Input() *[]byte { return &r.input }

// Members of serviceReplicaStatus
func (r *serviceReplicaStatus) Ready() *int { return &r.ready }

// ReadyCount reads ready from a non-addressable value, such as a call result.
func (r serviceReplicaStatus) ReadyCount() int { return r.ready }
func (r serviceReplicaStatus) Managed() int    { return r.managed() }

// Members of stageSnapshotFixture
func (r *stageSnapshotFixture) Account() *state.Account  { return &r.account }
func (r *stageSnapshotFixture) App() *state.App          { return &r.app }
func (r *stageSnapshotFixture) Project() *state.Project  { return &r.project }
func (r *stageSnapshotFixture) Stage() *state.Deployment { return &r.stage }
func (r *stageSnapshotFixture) Store() **state.MemStore  { return &r.store }
func (r stageSnapshotFixture) RecreateStage(p0 context.Context, p1 *testing.T) {
	r.recreateStage(p0, p1)
}

// Members of standardNativeTestVMM
func (r *standardNativeTestVMM) BeforeNative() *func() { return &r.beforeNative }
func (r *standardNativeTestVMM) ColdBoots() *int       { return &r.coldBoots }
func (r *standardNativeTestVMM) Destroys() *int        { return &r.destroys }
func (r *standardNativeTestVMM) Snapshots() *int       { return &r.snapshots }

// Members of storeSettle
func (r *storeSettle) Mu() *sync.Mutex                                     { return &r.mu }
func (r *storeSettle) Since() *time.Time                                   { return &r.since }
func (r *storeSettle) Hold()                                               { r.hold() }
func (r *storeSettle) Observe(p0 error, p1 time.Time)                      { r.observe(p0, p1) }
func (r *storeSettle) Settled(p0 time.Time, p1 time.Duration) (bool, bool) { return r.settled(p0, p1) }

// Members of wakeCoord
func (r *wakeCoord) Cap() *int                              { return &r.cap }
func (r *wakeCoord) Inflight() *map[string][]*wakeCoordCall { return &r.inflight }

// Members of wakeCoordCall
func (r *wakeCoordCall) Waiters() *int { return &r.waiters }

// Members of wakeEnvironment
func (r *wakeEnvironment) Deployment() *state.Deployment { return &r.deployment }
func (r wakeEnvironment) ReusableFor(p0 string) bool     { return r.reusableFor(p0) }

// Members of wakeSnapshotChoice
func (r *wakeSnapshotChoice) ColdReason() *string       { return &r.coldReason }
func (r *wakeSnapshotChoice) Ok() *bool                 { return &r.ok }
func (r *wakeSnapshotChoice) Rejected() *state.Snapshot { return &r.rejected }
func (r *wakeSnapshotChoice) Snap() *state.Snapshot     { return &r.snap }
func (r *wakeSnapshotChoice) Tier() *string             { return &r.tier }

// Members of warmHintBroadcaster
func (r *warmHintBroadcaster) DroppedCount() uint64  { return r.droppedCount() }
func (r *warmHintBroadcaster) Emit(p0 WarmHintEvent) { r.emit(p0) }
func (r *warmHintBroadcaster) Subscribe(p0 int) (<-chan WarmHintEvent, func()) {
	return r.subscribe(p0)
}
func (r *warmHintBroadcaster) SubscriberCount() int { return r.subscriberCount() }

// CreateRuntimeWithRehearsalRun boots spec through createRuntimeWithStandards
// with the app's rehearsal run already read, as a wake hands it over.
// adr: 20261021090000
func CreateRuntimeWithRehearsalRun(ctx context.Context, vmm RoutedVMM, spec AppSpec, runID string) error {
	e := &Engine{vmm: vmm}
	// A wake's correlation envelope names the instance, so the boot needs no
	// instance lookup.
	ctx = wire.WithContext(ctx, wire.CorrelationFields{WakeID: "8f0e2b4c-2f3a-4c55-9d7e-0c1f6a2b3c4d", InstanceID: "instance", NodeID: "node", AppID: spec.AppID})
	ctx = withBootPrepared(ctx, bootPrepared{instanceID: "instance", rehearsalRunID: runID, haveRehearsal: true, haveCapture: true})
	_, err := e.createRuntimeWithStandards(ctx, "node", "instance", string(state.StateColdBooting), spec, nil, false)
	return err
}

// Members of workPool
func (r *workPool) Drain()                                          { r.drain() }
func (r *workPool) Submit(p0 workKind, p1 string, p2 func()) string { return r.submit(p0, p1, p2) }

// QueueRetryGroups exposes the queue retry last_error grouping (Hunt 12
// H12-34).
func QueueRetryGroups(items []string, statusByID map[string]TriggerDispatchResult) map[string][]string {
	out := map[string][]string{}
	for _, group := range queueRetryGroups(items, statusByID) {
		out[group.reason] = group.items
	}
	return out
}

// WarmCaptureInstanceGatesOpen exposes the warm-capture gates shared by the
// capture and the freeze decision (Hunt 12 H12-52).
var WarmCaptureInstanceGatesOpen = warmCaptureInstanceGatesOpen

// SettleTriggerDeadLetters runs the per-record DLQ settlement; queue selects
// the queue poller's Nack-first order (ADR-20261022203653).
func (r *Loop) SettleTriggerDeadLetters(ctx context.Context, t sqlc.Trigger, poller triggerSource, store storeLike, queue bool,
	recordIDs, items, reasons, lastErrors []string, attempts []int32) {
	claimed := make(map[string]sqlc.TriggerRecord, len(recordIDs))
	for _, id := range recordIDs {
		var record sqlc.TriggerRecord
		_ = record.ID.Scan(id)
		claimed[id] = record
	}
	r.settleTriggerDeadLetters(ctx, t, poller, store, queue, claimed, terminalTriggerResults{
		recordIDs: recordIDs, items: items, reasons: reasons, errors: lastErrors, attempts: attempts})
}

// ADR-20261024085817: a draining node keeps no resident work.
var PublishWarmFixture = publishWarmFixture

type WarmResumeFakeVMM = warmResumeFakeVMM

func NewWarmResumeFakeVMM() *warmResumeFakeVMM { return &warmResumeFakeVMM{fakeVMM: &fakeVMM{}} }

func (r *Engine) DrainRequestBound() *time.Duration { return &r.drainRequestBound }

func (r *warmResumeFakeVMM) ResumeCalls() *int { return &r.resumeCalls }

// ADR-20261024140000: build secrets resolve with state.ResolveRuntimeSecretSources;
// RuntimeMainSecretEntries is the wake's own serving delivery to compare it with.
func RuntimeMainSecretEntries(snapshot state.RuntimeAppValuesSnapshot, intent state.AppEnvironmentSecretIntent) ([]fcvm.SealedEnvEntry, error) {
	refs, err := state.DeploymentSecretReferences(snapshot.SecretGrants.OverrideEnvSecrets)
	if err != nil {
		return nil, err
	}
	delivery, err := sealedEnvDeliveryFromRowsWithIntent(snapshot.Secrets, snapshot.AccountID, snapshot.AppID, snapshot.Scope, refs, false, intent, true)
	if err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return withInheritedProjectSecrets(snapshot.InheritedSecrets, delivery.Entries), nil
	}
	return delivery.Entries, nil
}

var QueueDeadLetterError = queueDeadLetterError
var PrimeRuntimeBusyBackoff = &primeRuntimeBusyBackoff
var ApplicationStandardRuntimeProblem = applicationStandardRuntimeProblem
var HealthcheckGRPCForApp = healthcheckGRPCForApp
var StartupProbeForApp = startupProbeForApp

var RoutedPortRawTCPForApp = routedPortRawTCPForApp

// ADR-20261024225612 (CPU-compatible restore, per-platform snapshot slots).
var (
	SnapshotRestorableOn      = snapshotRestorableOn
	LegacySnapshotsRestorable = legacySnapshotsRestorable
)

func (r *Engine) XReusableSnapshotOn(ctx context.Context, depID, tier, nodeID string) (state.Snapshot, bool) {
	return r.reusableSnapshotOn(ctx, depID, tier, nodeID)
}

func (r *Engine) XEmitSnapshotWritten(ctx context.Context, nodeID string) {
	r.emitSnapshotWritten(ctx, "ins", time.Time{}, "dep", nodeID, "", "key", SnapshotBytes{}, state.SnapshotTierInit, nil)
}

// LastPayload is the newest notification payload on channel.
func (r *fakeNotifier) LastPayload(channel string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.events) - 1; i >= 0; i-- {
		if r.events[i].channel == channel {
			return r.events[i].payload, true
		}
	}
	return "", false
}

// WithPreWakeClockForTest starts a pre-wake clock with every stamp given.
func WithPreWakeClockForTest(ctx context.Context, rpc, ensure, env, leader time.Time) context.Context {
	return context.WithValue(ctx, preWakeClockKey{}, &preWakeClock{rpcStarted: rpc, ensureStarted: ensure, envReady: env, leader: leader})
}

// WithWakeStartedForTest is withWakeStarted.
func WithWakeStartedForTest(ctx context.Context, at time.Time) context.Context {
	return withWakeStarted(ctx, at)
}

// PreRPCWithPreWakeForTest is preRPCWithPreWake.
func PreRPCWithPreWakeForTest(ctx context.Context, t events.PreRPCTimings, attempt time.Time) events.PreRPCTimings {
	return preRPCWithPreWake(ctx, t, attempt)
}

// MarkPreWakeForTest stamps the ensure-started, environment-ready and leader
// marks in order.
func MarkPreWakeForTest(ctx context.Context) {
	markPreWake(ctx, preWakeEnsureStarted)
	markPreWake(ctx, preWakeEnvironmentReady)
	markPreWake(ctx, preWakeLeader)
}

// WithAgentsAllowedForTest sets the agents capability decision a standalone
// orchestrator holds runs with an agent step by.
func (o *WorkflowOrchestrator) WithAgentsAllowedForTest(allowed func(ctx context.Context, appID string) bool) *WorkflowOrchestrator {
	o.agentsAllowed = allowed
	return o
}

// WithCapabilitiesForTest gives a test loop an engine over store that
// decides capability flags with d.
func (l *Loop) WithCapabilitiesForTest(store state.Store, d *capflags.Decider) *Loop {
	l.engine = &Engine{store: store, capabilities: d}
	return l
}

var LogVMMBootFailure = logVMMBootFailure
var WorkerRecoveryRetryDelay = workerRecoveryRetryDelay

// NewCronPlanGate exposes the cron plan gate's admit decision.
func NewCronPlanGate(store state.AppOwnerReader) func(context.Context, state.App, state.Cron) bool {
	return newCronPlanGate(store).admit
}

var CronDue = cronDue

// XRunCronHistoryRetention runs the hourly cron history sweep once.
func (l *Loop) XRunCronHistoryRetention(ctx context.Context) { l.runCronHistoryRetention(ctx) }

// XRunCronPrewakeRetention runs the hourly cron pre-wake intent sweep once.
func (l *Loop) XRunCronPrewakeRetention(ctx context.Context) { l.runCronPrewakeRetention(ctx) }

// XCronPrewakeFires exposes cronPrewakeFires: per app the fire time and cron
// ID it would pre-wake for, and the apps it leaves to a fire under way.
func XCronPrewakeFires(crons []state.Cron, now time.Time, lead time.Duration) (map[string]time.Time, map[string]string, map[string]bool) {
	fires, busy := cronPrewakeFires(crons, now, lead)
	at := map[string]time.Time{}
	ids := map[string]string{}
	for app, f := range fires {
		at[app] = f.at
		ids[app] = f.cron.ID
	}
	return at, ids, busy
}

// XEventJobContinue is the recovery and backfill sweeps' failure decision.
// adr: 20261028095548 — a job whose own work failed was backed off, so the
// sweep goes on to the next one.
func (l *Loop) XEventJobContinue(work string, err error) bool { return l.eventJobContinue(work, err) }

// XKeepEventClaims runs the sweep's claim keeper with a test interval.
// adr: 20261028131500 — a sweep renews the claims it still holds.
func (l *Loop) XKeepEventClaims(ctx context.Context, every time.Duration, renew func(context.Context, time.Time) error) func() {
	l.eventClaimRenewalEvery = every
	return l.keepEventClaims(ctx, renew)
}

// XDispatchEventFanoutSweep submits a fanout sweep as the loop's wakes and
// safety tick do.
// adr: 20261029012000 — a pass that used its whole budget runs the next.
func (l *Loop) XDispatchEventFanoutSweep(ctx context.Context) { l.dispatchEventFanoutSweep(ctx) }

// XRepeatFullBatches is invocation retention's batch repeater.
// adr: 20261029012000 — a step repeats while its batches come back full.
var XRepeatFullBatches = repeatFullBatches

// XTriggerAppConsumes is the broker trigger's may-take-records check.
var XTriggerAppConsumes = triggerAppConsumes

// adr: 20261029190000 — event deliveries retry by their app's policy or the
// event delivery backoff.
func (d *Drain) XInvocationRetryDelay(ctx context.Context, inv state.Invocation) time.Duration {
	return d.invocationRetryDelay(ctx, inv)
}

func (d *Drain) XInvocationAttemptBudget(ctx context.Context, inv state.Invocation) int {
	return d.invocationAttemptBudget(ctx, inv)
}

// XCronDueOccurrences is the catch-up walk for schedule-policy and command crons.
var XCronDueOccurrences = cronDueOccurrences

// XHoldFinancialAdmission makes the drain's budget admission refuse every
// app with err, as a held strict compute budget does.
func (d *Drain) XHoldFinancialAdmission(err error) {
	d.financialAdmission = func(context.Context, state.Store, state.App, string, string, time.Time) error { return err }
}

// CustomerCapacityProblem exposes the customer restatement of a node-budget
// refusal, built from a refusal carrying the given blockers.
func CustomerCapacityProblem(detail string, blockers ...api.WorkerAdmissionBlocker) *api.Problem {
	return customerCapacityProblem(explainAdmission(api.ErrCapacity(detail), blockers...))
}

// NodeCapacityProblem and AdmissionBlockers reach the durable guard's refusal
// mapping (ADR 20261031190030).
func (r *Engine) NodeCapacityProblem(err error) error { return r.nodeCapacityProblem(err) }
func AdmissionBlockers(err error) []api.WorkerAdmissionBlocker {
	return admissionBlockers(err)
}

// AppVCPUs, AppCPUMillicores and AppCPUWeight expose an app instance's CPU,
// which follows its size (ADR-20261109172421). AppCPUBookingMillicores is
// exported by guest_vcpus.go itself, for pkg/fcvm's metal tests.
func AppVCPUs(app state.App) int         { return appVCPUs(app) }
func AppCPUMillicores(app state.App) int { return appCPUMillicores(app) }
func AppCPUWeight(app state.App) int32   { return appCPUWeight(app) }

// ReportNodeMemory, NodeFrozenCount and UnreportedNodeUsedMB reach the node
// memory report (ADR 20261101091815).
func (r *Engine) ReportNodeMemory(ctx context.Context, now time.Time) {
	r.reportNodeMemory(ctx, r.store.(state.NodeMemoryReportStore), now)
}
func (r *Engine) NodeFrozenCount(nodeID string) int { return r.nodeFrozenCount(nodeID) }
func (r *Engine) UnreportedNodeUsedMB(node state.ComputeNode, bookedMB int64) int64 {
	return r.unreportedNodeUsedMB(node, bookedMB)
}

// MarkRestartInFlight records appID as restarting, as restartApp does, until
// the returned func runs.
func (e *Engine) MarkRestartInFlight(appID string) func() {
	e.restartMu.Lock()
	defer e.restartMu.Unlock()
	if e.restartInFlight == nil {
		e.restartInFlight = make(map[string]*restartCall)
	}
	call := &restartCall{done: make(chan struct{})}
	e.restartInFlight[appID] = call
	return func() {
		e.restartMu.Lock()
		defer e.restartMu.Unlock()
		delete(e.restartInFlight, appID)
		close(call.done)
	}
}

// Broker trigger delivery (ADR-20261101093512).
func (r *Loop) TriggerClaimRenewInterval() *time.Duration { return &r.triggerClaimRenewInterval }

var WriteTriggerClaimOutcome = writeTriggerClaimOutcome
var NATSConsumerConfig = natsConsumerConfig
var NATSRecordID = natsRecordID

type NATSConfig = natsConfig
type NATSMsg = natsMsg

const TriggerReasonPayloadTooLarge = triggerReasonPayloadTooLarge
const TriggerReasonRateLimited = triggerReasonRateLimited

// NewNATSPollerWithMessages is a NATS poller holding msgs in flight, keyed
// by record ID, without a JetStream consumer.
func NewNATSPollerWithMessages(msgs map[string]NATSMsg) TriggerSource {
	return &natsPoller{stream: "events", inFlight: msgs}
}

// RedeliverNATS puts msg back in flight under id, as a Poll would.
func RedeliverNATS(src TriggerSource, id string, msg NATSMsg) {
	p := src.(*natsPoller)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inFlight[id] = msg
}

// WithCronSweepSlice sets how long one pass of the cron sweep may dispatch.
func (r *Loop) WithCronSweepSlice(d time.Duration) *Loop { r.cronSweepSlice = d; return r }

// RunCronSweep runs one continuation pass of the minute's cron sweep.
func (r *Loop) RunCronSweep(ctx context.Context) { r.runCronSweep(ctx) }

// TakeCronSweepResume reports, and consumes, a pending request to continue
// the cron sweep.
func (r *Loop) TakeCronSweepResume() bool {
	select {
	case <-r.cronResume:
		return true
	default:
		return false
	}
}

// XFireNowRefusal is the requester-facing reason for a refused manual run.
var XFireNowRefusal = fireNowRefusal

// CoalesceInvocationDue exposes the drain's notification burst collapse.
var CoalesceInvocationDue = coalesceInvocationDue

// DrainLeaseRecoveryDue replays nows through one drain lease recovery clock.
func DrainLeaseRecoveryDue(every time.Duration, nows ...time.Time) []bool {
	r := drainLeaseRecovery{every: every}
	due := make([]bool, len(nows))
	for i, now := range nows {
		due[i] = r.due(now)
	}
	return due
}

// ReconcileFinancialBudgetStopsForTick runs the reaper tick's strict compute
// sweep over apps: one bulk read, then each app (ADR 20261102160622).
func (r *Engine) ReconcileFinancialBudgetStopsForTick(ctx context.Context, apps []state.App) error {
	pre := r.loadStrictComputePreload(ctx, apps)
	if pre == nil {
		return errors.New("the store cannot preload the strict compute sweep")
	}
	var errs []error
	for _, app := range apps {
		errs = append(errs, r.reconcileFinancialBudgetStops(ctx, app.ID, pre))
	}
	return errors.Join(errs...)
}

// ReconcileFinancialBudgetStopsWithPreload runs one app's sweep with a given
// tick preload.
func (r *Engine) ReconcileFinancialBudgetStopsWithPreload(ctx context.Context, appID string, rows []state.Instance, leases map[string]financial.ComputeLease) error {
	return r.reconcileFinancialBudgetStops(ctx, appID, &strictComputePreload{rows: map[string][]state.Instance{appID: rows}, leases: leases})
}

// RecordRunningReasonObservations runs the reaper's "why is it running"
// recorder (ADR 20261102205122).
func (l *Loop) RecordRunningReasonObservations(ctx context.Context, apps []state.App, snapshot []InstanceInfo, now time.Time) {
	l.recordRunningReasonObservations(ctx, apps, snapshot, now)
}

// StrictComputeSweepIdle reports whether the reaper tick's strict compute
// sweep skips app (ADR 20261102205122).
func (r *Engine) StrictComputeSweepIdle(ctx context.Context, apps []state.App, app state.App) bool {
	return r.loadStrictComputePreload(ctx, apps).idle(app, r.financialBudgetNow())
}

// LockApp, TryLockApp and AppLocks reach the per-app serialisation locks
// (ADR 20261102160622).
func (r *Engine) LockApp(appID string) func() { return r.lockApp(appID) }
func (r *Engine) TryLockApp(appID string) (func(), bool) {
	return r.tryLockApp(appID)
}
func (r *Engine) AppLocks() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.appMu)
}

// OpenWorkflowDueGate is one dispatch tick's workflow due gate over read.
func OpenWorkflowDueGate(read state.WorkflowRunDueReader) func(context.Context) bool {
	g := &workflowDueGate{read: read}
	return g.open
}

// DataRepairRecoveryDue replays nows through one rehearsal coordinator's
// recovery spacing; pending keeps a claim pending throughout.
func DataRepairRecoveryDue(pending bool, nows ...time.Time) []bool {
	c := &DataRepairRehearsalCoordinator{pendingClaims: map[string]core.RehearsalFrame{}}
	if pending {
		c.pendingClaims["claim"] = core.RehearsalFrame{}
	}
	due := make([]bool, len(nows))
	for i, now := range nows {
		due[i] = c.recoveryDue(now)
	}
	return due
}

// NextLogFollowPoll exposes the follow stream's discovery backoff (O20).
var NextLogFollowPoll = nextLogFollowPoll

// Bounds of the follow stream's discovery poll.
const (
	LogFollowPollMin = logFollowPollMin
	LogFollowPollMax = logFollowPollMax
)

// FailInterruptedFireNowRequests runs the interrupted manual-run sweep once.
func (r *Loop) FailInterruptedFireNowRequests(ctx context.Context) {
	r.failInterruptedFireNowRequests(ctx)
}

func ProjectPrivateNetworkForTest(store state.Store, app state.App) AppSpec {
	p := (&Engine{store: store}).privateNetworkProjection(context.Background(), app)
	return AppSpec{PrivateNetworkCIDRs: p.CIDRs, PrivateNetworkAllowedCIDRs: p.AllowedCIDRs, PrivateNetworkFirewallRules: p.FirewallRules, PrivateNetworkID: p.NetworkID, PrivateNetworkAddress: p.Address}
}

func StaticEgressWirePolicyForTest(spec AppSpec) (string, bool) {
	p := spec.toProto()
	return p.GetStaticEgressIp(), p.GetStaticEgressExcluded()
}

// RealtimeIdleDelays observes claims of the given sizes on a fresh realtime
// poller and returns the idle delay after each.
func RealtimeIdleDelays(sizes []int) []time.Duration {
	p := &realtimePoller{}
	now := time.Unix(1_000, 0)
	out := make([]time.Duration, 0, len(sizes))
	for _, n := range sizes {
		batch := state.RealtimeConsumerGroupBatch{Claims: make([]state.RealtimeConsumerGroupClaim, n)}
		p.observeClaim(batch, now)
		if p.idle(now) != (p.idleDelay > 0) || p.idle(now.Add(p.idleDelay)) {
			panic("idle window does not match the delay")
		}
		out = append(out, p.idleDelay)
	}
	return out
}

// KeyedLocks exposes keyedLocks to sched_test (ADR 20261104143005).
type KeyedLocks = keyedLocks

func (k *keyedLocks) Lock(key string) func() { return k.lock(key) }
func (k *keyedLocks) Size() int              { return k.size() }

// VMMRequestConcurrency exposes vmmRequestConcurrency (ADR-20261101215228).
func VMMRequestConcurrency(app state.App, limits api.Limits) int32 {
	return vmmRequestConcurrency(app, limits)
}

// DrainWithdrawsRoutes exposes drainWithdrawsRoutes to package sched_test.
func DrainWithdrawsRoutes(ins state.Instance) bool { return drainWithdrawsRoutes(ins) }

// XNewVMMClient wraps a generated vmmd client for tests of VMMClient's
// mapping of vmmd answers (ADR-20261106214916).
func XNewVMMClient(cli vmmdpb.VmmdClient) *VMMClient { return &VMMClient{cli: cli} }

// XBootCounts reports the fake's cold boots, snapshots and destroys.
func (f *fakeVMM) XBootCounts() (coldBoots, snapshots, destroys int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.coldBoots, f.snapshots, f.destroys
}

// XFillLedger admits a resident on nodeID that holds percent of the node's
// admission ceiling (ADR-20261106214916 headroom tests).
func XFillLedger(t testing.TB, r *SnapshotRefresher, nodeID string, percent int) {
	t.Helper()
	l := r.e.ledger
	ceiling := l.CeilingForNode(nodeID)
	if err := l.Admit(Request{
		Instance: "fill-" + nodeID, AppID: "fill-" + nodeID, Plan: api.PlanScale, RAMMB: ceiling * percent / 100,
		Kind: KindSnapshotPrime, NodeID: nodeID, NodeCeilingMB: ceiling,
	}); err != nil {
		t.Fatalf("fill ledger: %v", err)
	}
}

// XSetNow replaces the refresher's clock.
func (r *SnapshotRefresher) XSetNow(now func() time.Time) { r.now = now }

// XSetNow pins the engine clock (stale instance hint tests).
func (e *Engine) XSetNow(now func() time.Time) { e.now = now }

// XResidentRAMForNode is the refresher engine's ledger residency on nodeID.
func (r *SnapshotRefresher) XResidentRAMForNode(nodeID string) int {
	return r.e.ledger.ResidentRAMForNode(nodeID)
}

// XCPUAdmissionWouldRefuse is how many admissions gate counted past a node's
// CPU budgets (ADR-20261109172421).
func (l *NodeLedger) XCPUAdmissionWouldRefuse(gate string) float64 {
	return promtestutil.ToFloat64(l.cpuAdmission.wouldRefuse.WithLabelValues(gate))
}

// XCPUOverBudget is the refusal the ledger's vCPU or CPU budget would have
// made for r on its node now, nil within both (ADR-20261109172421): Admit
// counts it and admits. The vCPU budget is reported first.
func (l *NodeLedger) XCPUOverBudget(r Request) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	node := l.resident[r.NodeID]
	if node == nil {
		node = &nodeReservation{}
	}
	if over := l.cpuOverBudget_locked(r, node); len(over) > 0 {
		return over[0].err
	}
	return nil
}

// XChooseWithCPUAdmission places r over nodes as the engine's placement
// snapshot does, and returns how many refusals the placement gate counted.
func XChooseWithCPUAdmission(nodes []state.ComputeNode, usedMB, usedVCPU, usedCPU map[string]int64, r Request) (Placement, float64, error) {
	c := newCPUAdmission()
	p, err := placementSnapshot{nodes: nodes, usedMB: usedMB, usedVCPU: usedVCPU, usedCPUMillicores: usedCPU, cpu: c}.choose(r)
	return p, promtestutil.ToFloat64(c.wouldRefuse.WithLabelValues(CPUGatePlacement)), err
}

// NodeBudgetRefusal builds the scheduler's node-budget refusal carrying the
// given blockers, as placement returns it.
func NodeBudgetRefusal(detail string, blockers ...api.WorkerAdmissionBlocker) error {
	return explainAdmission(api.ErrCapacity(detail), blockers...)
}

// FinishFailedPrime reaches the decision dispatchPrime makes after a prime
// failed its retries.
func (r *Loop) FinishFailedPrime(ctx context.Context, appID, deploymentID string, err error) {
	r.finishFailedPrime(ctx, appID, deploymentID, 1, err)
}

// XInitPrimePath exposes the init snapshot priming path choice
// (ADR-20261114153000).
var XInitPrimePath = initPrimePath

// PollStoredTriggerReplays polls a stored-replay source over records with
// trigger t, as dispatchOneTrigger does after the record-rate reservation.
func PollStoredTriggerReplays(records []sqlc.TriggerRecord, t sqlc.Trigger) PollResult {
	return (&storedTriggerReplaySource{records: records, kind: t.Kind}).Poll(context.Background(), t)
}

// DrainQueuePushLane runs one push lane over dispatch (ADR-972 amendment
// 2026-11-19).
func DrainQueuePushLane(ctx context.Context, dispatch func(context.Context) error) error {
	return drainQueuePushLane(ctx, dispatch)
}

// ReportTriggerPoll records a poll's record count, as dispatchOneTrigger does.
func ReportTriggerPoll(ctx context.Context, records int) { reportTriggerPoll(ctx, records) }

// ErrTriggerGatewayDispatch marks a batch the gateway could not take.
var ErrTriggerGatewayDispatch = errTriggerGatewayDispatch

// InvocationErrorText is the last_error text of a failed invocation.
var InvocationErrorText = invocationErrorText

func (e *Engine) XWithWorkloadS3Env(app state.App, env []fcvm.APIEnvEntry) []fcvm.APIEnvEntry {
	return e.withWorkloadS3Env(app, env)
}

// StaticEgressNodesForTest exposes the static egress placement lookup
// (ADR-20261128090000).
func StaticEgressNodesForTest(ctx context.Context, store state.Store, accountID, ip string) (bool, []string, error) {
	return staticEgressNodes(ctx, store, accountID, ip)
}

// SandboxCaptureTimeout exposes sandboxCaptureTimeout (ADR-20261124075005 amendment 5).
func SandboxCaptureTimeout(spec SandboxSpec) time.Duration { return sandboxCaptureTimeout(spec) }

// SandboxSnapshotAbandoned exposes sandboxSnapshotAbandoned.
const SandboxSnapshotAbandoned = sandboxSnapshotAbandoned

// PrewarmHasHeadroom exposes prewarmHasHeadroom (ADR-20261128180407 amendment 2 §5).
func PrewarmHasHeadroom(residentMB, ceilingMB, ramMB int) bool {
	return prewarmHasHeadroom(residentMB, ceilingMB, ramMB)
}

// WithPendingLayerPlacementForTest exposes withPendingLayerPlacement
// (ADR-20261204195146).
func (e *Engine) WithPendingLayerPlacementForTest(ctx context.Context, r Request, app state.App, dep state.Deployment) (Request, error) {
	return e.withPendingLayerPlacement(ctx, r, app, dep)
}

// RetryPendingLayerPlacementForTest exposes retryPendingLayerPlacement.
func (e *Engine) RetryPendingLayerPlacementForTest(ctx context.Context, r *Request, deploymentID string, placeErr error) (bool, error) {
	return e.retryPendingLayerPlacement(ctx, r, deploymentID, placeErr)
}

// SetPendingLayerPollForTest shortens the pending-layer poll; the returned
// func restores it.
func SetPendingLayerPollForTest(d time.Duration) func() {
	old := pendingLayerPoll
	pendingLayerPoll = d
	return func() { pendingLayerPoll = old }
}

// SetCompletionRetryDelays shortens the completion retry waits for a test.
func SetCompletionRetryDelays(t *testing.T, delays ...time.Duration) {
	t.Helper()
	previous := completionRetryDelays
	completionRetryDelays = delays
	t.Cleanup(func() { completionRetryDelays = previous })
}

// SetNodeLocalColdFallback makes restores fall back to a cold boot for this
// node's reasons, which keep the snapshot live for other nodes.
func (f *fakeVMM) SetNodeLocalColdFallback() {
	f.forceColdFallback = true
	f.restoreFallbackReason = fcvm.RestoreFallbackNodeLocal
}

// SetRestoreHookRejects makes restores fall back to a cold boot because the
// app's after_restore hook rejected them, or restore again.
func (f *fakeVMM) SetRestoreHookRejects(rejects bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forceColdFallback, f.restoreFallbackReason = rejects, ""
	if rejects {
		f.restoreFallbackReason = fcvm.WakeReasonAfterRestoreFailed
	}
}

// RestoreHookHoldFor exposes restoreHookHoldFor.
var RestoreHookHoldFor = restoreHookHoldFor

// XRejectRestores records n rejected restores of a deployment that all
// started at startedAt, and returns the rejections counted.
func (e *Engine) XRejectRestores(deploymentID string, startedAt time.Time, n int) int {
	counted := 0
	for range n {
		counted, _ = e.restoreHooks.reject(deploymentID, [32]byte{}, startedAt, e.clock())
	}
	return counted
}

// RestoreHookInputs identifies a boot's configuration by its fence
// fingerprint and inputs, as the recapture hold compares it.
func RestoreHookInputs(fingerprint string, inputs state.RuntimeConfigInputs) [32]byte {
	return restoreHookInputs(&bootInput{configFence: state.RuntimeAppConfigFence{Fingerprint: fingerprint}, runtimeInputs: &inputs})
}

// XWarmSnapshots is how many warm captures the fake took.
func (f *fakeVMM) XWarmSnapshots() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.warmSnapshots
}

// InvocationCapability exposes invocationCapability (ADR-20261026201726
// amendment 2026-12-10: a cron run replay is gated by crons).
var InvocationCapability = invocationCapability

// EnvironmentGitOpsPrefixRunFrom exposes environmentGitOpsPrefixRunFrom
// (ADR-20261211103408 amendment 1: a lookup error is not a contract mismatch).
var EnvironmentGitOpsPrefixRunFrom = environmentGitOpsPrefixRunFrom

// ExecutionStartPath exposes executionStartPath (ADR-171 amendment 6).
var ExecutionStartPath = executionStartPath

// SandboxResumePreferredNodes exposes (*SandboxResume).preferredNodes.
func SandboxResumePreferredNodes(r *SandboxResume) []string { return r.preferredNodes() }

// AgentTriggerOutcome and AgentAdmissionFailure expose how triggers and
// workflow steps answer a refused agent run (ADR-20261224190100).
var (
	AgentTriggerOutcome   = agentTriggerOutcome
	AgentAdmissionFailure = agentAdmissionFailure
	PullRequestEventTime  = pullRequestEventTime
)

// DesktopActionToVMMD is a desktop action's fields on vmmd's stream.
var DesktopActionToVMMD = desktopActionToVMMD
