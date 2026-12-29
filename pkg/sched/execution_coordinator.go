package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	DefaultExecutionDispatchConcurrency = 1
	MaxExecutionDispatchConcurrency     = 32
	defaultExecutionQueueAccountLimit   = 64
	defaultExecutionLeaseDuration       = 15 * time.Second
	defaultExecutionLeaseRenewInterval  = 5 * time.Second
	defaultExecutionPollInterval        = 200 * time.Millisecond
	defaultExecutionSweepInterval       = time.Second
	defaultExecutionDestroyTimeout      = 10 * time.Second
	defaultExecutionFinalizeTimeout     = 5 * time.Second
	defaultExecutionSweepLimit          = 100
)

// ErrExecutionCoordinatorNotWired prevents an enabled coordinator from
// claiming durable work without both its store and disposable-VM backend.
var ErrExecutionCoordinatorNotWired = errors.New("sched: execution coordinator is not fully wired")

// ExecutionCoordinatorConfig controls scheduler mechanics, not caller-visible
// resource limits. The latter remain centralized in pkg/api/limits.go.
// Enabled defaults to false so adding the coordinator to schedd cannot expose
// execution before the vmmd adapter and isolation acceptance suite land.
type ExecutionCoordinatorConfig struct {
	Enabled       bool
	Owner         string
	MaxConcurrent int
	// ExtendedConcurrent reserves a separate bounded worker lane. Zero keeps legacy unfiltered workers.
	ExtendedConcurrent int
	// QueueAccountLimit bounds the number of account buckets consulted for a
	// fair claim. It is a scheduler bound, not a customer-facing quota.
	QueueAccountLimit  int
	LeaseDuration      time.Duration
	LeaseRenewInterval time.Duration
	PollInterval       time.Duration
	SweepInterval      time.Duration
	DestroyTimeout     time.Duration
	FinalizeTimeout    time.Duration
	SweepLimit         int
	// Metrics is optional. When supplied, the coordinator emits only bounded,
	// payload-free execution lifecycle signals through the schedd registry.
	Metrics *wire.OpsMetrics
}

// ExecutionRestoreRequest is the payload-free machine envelope supplied to
// the disposable-VM backend. Restore must prepare a fresh jail, cgroup, and
// scratch drive with no tenant network namespace, but must not run caller code.
type ExecutionRestoreRequest struct {
	EnvironmentID string
	Profile       api.ExecutionProfile
	ID            string
	AccountID     string
	NodeID        string
	Plan          api.Plan
	Runtime       api.ExecutionRuntime
	NetworkMode   api.ExecutionNetworkMode
	Limits        api.ResolvedExecutionLimits
	DeadlineAt    time.Time
	// LeaseToken and OutboundIntegrationIDs are host-only broker metadata.
	// They are forwarded to vmmd only when this execution has an outbound
	// integration grant and are never copied into the guest request or manifest.
	LeaseToken             string   `json:"-"`
	OutboundIntegrationIDs []string `json:"-"`
	// NetworkAllow holds the domain names an allowlist Run may reach
	// (ADR-20261224160000); it is set exactly when NetworkMode is allowlist.
	NetworkAllow []string
	// Machine fields are resolved by the scheduler from the immutable runtime
	// snapshot catalog. They are payload-free and are forwarded only to vmmd's
	// dedicated RestoreExecution RPC.
	KernelKey     string
	BaseKey       string
	LayerKey      string
	Snapshot      SnapshotRef
	VcpuCount     int
	MemSizeMiB    int
	CPUMillicores int
	// StartupCPUBoost asks vmmd for one full CPU while the Run starts and
	// shortly after (ADR-171 amendment 14).
	StartupCPUBoost bool
}

// ExecutionPayload stays opaque to the coordinator. The future vmmd adapter
// owns authenticated decryption and delivery to the guest after restore.
type ExecutionPayload struct {
	Sealed []byte
	KID    string
}

// ExecutionOutcome is the bounded, caller-safe result returned by a restored
// guest session. Host paths, protocol frames, and backend errors must not be
// placed in FailureMessage.
type ExecutionOutcome struct {
	ResultValidation *api.ExecutionResultValidation
	Status           api.ExecutionStatus
	Artifacts        []api.ExecutionArtifact
	Result           json.RawMessage
	Stdout           string
	Stderr           string
	OutputTruncated  bool
	ExitCode         *int
	FailureCode      string
	FailureMessage   string
	Usage            api.ExecutionUsage
	// OutputEventsPersisted tells the store that stdout/stderr were already
	// appended by the live event sink and must not be emitted again during
	// terminalization.
	OutputEventsPersisted bool
}

// ExecutionSession is one restored-or-cold-booted disposable microVM.
// Execute must honor ctx cancellation. Destroy must be idempotent.
type ExecutionSession interface {
	Execute(ctx context.Context, payload ExecutionPayload) (ExecutionOutcome, error)
	Destroy(ctx context.Context) error
}

// ExecutionBackend prepares isolated sessions. If Restore returns an error it
// must already have removed every partial host allocation it created. Once a
// session is returned, the coordinator calls Destroy on every path.
type ExecutionBackend interface {
	Restore(ctx context.Context, request ExecutionRestoreRequest) (ExecutionSession, error)
}

// ExecutionCoordinator claims durable execution intents, maintains their
// leases, fences payload dispatch, and acknowledges terminal state only after
// the disposable VM has been destroyed.
type ExecutionCoordinator struct {
	store            state.ExecutionStore
	backend          ExecutionBackend
	claimResolver    ExecutionClaimRequestResolver
	config           ExecutionCoordinatorConfig
	metrics          *wire.OpsMetrics
	log              *slog.Logger
	now              func() time.Time
	fairMu           sync.Mutex
	fairCursor       string
	fairClassCursors map[api.ExecutionClass]string
	admitter         ExecutionAdmitter
}

// ExecutionClaimRequestResolver supplies the trusted machine envelope for a
// claimed execution. Keeping this as an optional seam preserves the narrow
// coordinator tests while allowing schedd to attach catalog/plan resolution.
type ExecutionClaimRequestResolver interface {
	ResolveExecutionClaim(context.Context, state.ExecutionClaim) (ExecutionRestoreRequest, error)
}

// NewExecutionCoordinator constructs a disabled-by-default scheduler. Callers
// must explicitly set config.Enabled before Run will claim work.
func NewExecutionCoordinator(store state.ExecutionStore, backend ExecutionBackend, config ExecutionCoordinatorConfig, log *slog.Logger) *ExecutionCoordinator {
	if log == nil {
		log = slog.Default()
	}
	return &ExecutionCoordinator{
		store: store, backend: backend, config: normalizeExecutionCoordinatorConfig(config), metrics: config.Metrics, log: log, now: time.Now,
	}
}

// WithClaimResolver attaches the scheduler-owned claim-to-machine resolver.
// A nil resolver leaves the legacy request projection in place; production
// execution dispatch supplies one before enabling the coordinator.
func (c *ExecutionCoordinator) WithClaimResolver(resolver ExecutionClaimRequestResolver) *ExecutionCoordinator {
	if c != nil {
		c.claimResolver = resolver
	}
	return c
}

func normalizeExecutionCoordinatorConfig(config ExecutionCoordinatorConfig) ExecutionCoordinatorConfig {
	if config.ExtendedConcurrent < 0 {
		config.ExtendedConcurrent = 0
	}
	if config.ExtendedConcurrent > api.ExecutionExtendedDispatchWorkers {
		config.ExtendedConcurrent = api.ExecutionExtendedDispatchWorkers
	}
	config.Owner = strings.TrimSpace(config.Owner)
	if config.Owner == "" {
		config.Owner = "schedd"
	}
	if config.MaxConcurrent <= 0 {
		config.MaxConcurrent = DefaultExecutionDispatchConcurrency
	}
	if config.MaxConcurrent > MaxExecutionDispatchConcurrency {
		config.MaxConcurrent = MaxExecutionDispatchConcurrency
	}
	if config.QueueAccountLimit <= 0 {
		config.QueueAccountLimit = defaultExecutionQueueAccountLimit
	}
	if config.QueueAccountLimit > 1000 {
		config.QueueAccountLimit = 1000
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = defaultExecutionLeaseDuration
	}
	if config.LeaseRenewInterval <= 0 || config.LeaseRenewInterval >= config.LeaseDuration {
		config.LeaseRenewInterval = config.LeaseDuration / 3
	}
	if config.LeaseRenewInterval <= 0 {
		config.LeaseRenewInterval = time.Millisecond
	}
	if config.PollInterval <= 0 {
		config.PollInterval = defaultExecutionPollInterval
	}
	if config.SweepInterval <= 0 {
		config.SweepInterval = defaultExecutionSweepInterval
	}
	if config.DestroyTimeout <= 0 {
		config.DestroyTimeout = defaultExecutionDestroyTimeout
	}
	if config.FinalizeTimeout <= 0 {
		config.FinalizeTimeout = defaultExecutionFinalizeTimeout
	}
	if config.SweepLimit <= 0 {
		config.SweepLimit = defaultExecutionSweepLimit
	}
	if config.SweepLimit > 1000 {
		config.SweepLimit = 1000
	}
	return config
}

// Run performs one recovery sweep, then starts a bounded claim pool and a
// periodic recovery sweep. It returns nil after ctx cancellation.
func (c *ExecutionCoordinator) Run(ctx context.Context) error {
	if c == nil || !c.config.Enabled {
		return nil
	}
	if c.store == nil || c.backend == nil {
		return ErrExecutionCoordinatorNotWired
	}
	if c.metrics != nil {
		c.metrics.SetExecutionWorkers(c.config.MaxConcurrent + c.config.ExtendedConcurrent)
	}
	if _, err := c.SweepOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
		c.log.Warn("schedd: execution initial recovery sweep failed", "error_class", executionErrorClass(err))
	}
	c.observeQueuePressure(ctx)

	turn, extendedTurn := newClaimTurn(), newClaimTurn()
	var workers sync.WaitGroup
	workers.Add(c.config.MaxConcurrent + c.config.ExtendedConcurrent + 1)
	for i := 0; i < c.config.MaxConcurrent; i++ {
		go func() {
			defer workers.Done()
			class := api.ExecutionClass("")
			if c.config.ExtendedConcurrent > 0 {
				class = api.ExecutionClassStandard
			}
			c.runWorker(ctx, class, turn)
		}()
	}
	for i := 0; i < c.config.ExtendedConcurrent; i++ {
		go func() { defer workers.Done(); c.runWorker(ctx, api.ExecutionClassExtended, extendedTurn) }()
	}
	go func() {
		defer workers.Done()
		c.runSweeper(ctx)
	}()
	<-ctx.Done()
	workers.Wait()
	return nil
}

// ProcessNext claims and fully handles at most one execution. The bool is
// false when no eligible queued intent exists.
func (c *ExecutionCoordinator) ProcessNext(ctx context.Context) (bool, error) {
	return c.processNextForClass(ctx, "")
}
func (c *ExecutionCoordinator) processNextForClass(ctx context.Context, class api.ExecutionClass) (bool, error) {
	if c == nil || c.store == nil || c.backend == nil {
		return false, ErrExecutionCoordinatorNotWired
	}
	claim, claimed, err := c.claimForClass(ctx, class)
	if err != nil || !claimed {
		return claimed, err
	}
	return true, c.processClaim(ctx, claim)
}

// claimForClass claims the next queued run; false without an error means the
// queue has none.
func (c *ExecutionCoordinator) claimForClass(ctx context.Context, class api.ExecutionClass) (state.ExecutionClaim, bool, error) {
	claim, err := c.claimNextForClass(ctx, class)
	if errors.Is(err, state.ErrNotFound) {
		return state.ExecutionClaim{}, false, nil
	}
	if err != nil {
		return state.ExecutionClaim{}, false, fmt.Errorf("sched: claim execution: %w", err)
	}
	if claim.LeaseToken == nil || *claim.LeaseToken == "" {
		return state.ExecutionClaim{}, true, fmt.Errorf("sched: claimed execution %s without lease token", claim.ID)
	}
	return claim, true, nil
}

// claimNextForClass spreads concurrent workers across accounts when the durable store
// exposes the queue-account extension. The cursor is process-local and only
// chooses the starting bucket; PostgreSQL/MemStore still provide the durable
// SKIP LOCKED claim fence. Older stores retain the global oldest-first path.
func (c *ExecutionCoordinator) claimNextForClass(ctx context.Context, class api.ExecutionClass) (state.ExecutionClaim, error) {
	claimedAt := c.now().UTC()
	queueStore, ok := c.store.(state.ExecutionQueueStore)
	if !ok {
		if class != "" {
			filtered, ok := c.store.(state.ExecutionClassQueueStore)
			if !ok {
				return state.ExecutionClaim{}, ErrExecutionCoordinatorNotWired
			}
			return filtered.ClaimExecutionForClass(ctx, "", c.config.Owner, class, claimedAt, c.config.LeaseDuration)
		}
		return c.store.ClaimExecution(ctx, c.config.Owner, claimedAt, c.config.LeaseDuration)
	}
	var accounts []state.ExecutionQueueAccount
	var err error
	if cursorStore, ok := c.store.(state.ExecutionQueueCursorStore); ok {
		c.fairMu.Lock()
		after := c.fairCursor
		if class != "" {
			after = c.fairClassCursors[class]
		}
		c.fairMu.Unlock()
		accounts, err = cursorStore.ListExecutionQueueAccountsAfter(ctx, claimedAt, after, c.config.QueueAccountLimit)
		if err == nil && len(accounts) == 0 && after != "" {
			accounts, err = cursorStore.ListExecutionQueueAccountsAfter(ctx, claimedAt, "", c.config.QueueAccountLimit)
		}
	} else {
		accounts, err = queueStore.ListExecutionQueueAccounts(ctx, claimedAt, c.config.QueueAccountLimit)
	}
	if err != nil {
		return state.ExecutionClaim{}, fmt.Errorf("sched: list execution queue accounts: %w", err)
	}
	if len(accounts) == 0 {
		return state.ExecutionClaim{}, state.ErrNotFound
	}
	sort.Slice(accounts, func(i, j int) bool {
		return accounts[i].AccountID < accounts[j].AccountID
	})
	for i := 0; i < len(accounts); i++ {
		accountID := c.nextFairAccountForClass(accounts, class)
		var claim state.ExecutionClaim
		var err error
		if class != "" {
			filtered, ok := c.store.(state.ExecutionClassQueueStore)
			if !ok {
				return state.ExecutionClaim{}, ErrExecutionCoordinatorNotWired
			}
			claim, err = filtered.ClaimExecutionForClass(ctx, accountID, c.config.Owner, class, claimedAt, c.config.LeaseDuration)
		} else {
			claim, err = queueStore.ClaimExecutionForAccount(ctx, accountID, c.config.Owner, claimedAt, c.config.LeaseDuration)
		}
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return state.ExecutionClaim{}, err
		}
		return claim, nil
	}
	return state.ExecutionClaim{}, state.ErrNotFound
}

func (c *ExecutionCoordinator) nextFairAccountForClass(accounts []state.ExecutionQueueAccount, class api.ExecutionClass) string {
	c.fairMu.Lock()
	defer c.fairMu.Unlock()
	cursor := c.fairCursor
	if class != "" {
		cursor = c.fairClassCursors[class]
	}
	start := 0
	if cursor != "" {
		start = len(accounts)
		for i, account := range accounts {
			if account.AccountID > cursor {
				start = i
				break
			}
		}
		if start == len(accounts) {
			start = 0
		}
	}
	selected := accounts[start].AccountID
	if class == "" {
		c.fairCursor = selected
	} else {
		if c.fairClassCursors == nil {
			c.fairClassCursors = map[api.ExecutionClass]string{}
		}
		c.fairClassCursors[class] = selected
	}
	return selected
}

func (c *ExecutionCoordinator) observeQueuePressure(ctx context.Context) {
	if c == nil || c.metrics == nil {
		return
	}
	queueStore, ok := c.store.(state.ExecutionQueueStore)
	if !ok {
		return
	}
	at := c.now().UTC()
	stats, err := queueStore.ExecutionQueueStats(ctx, at)
	if err != nil {
		c.log.Warn("schedd: execution queue metrics failed", "error_class", executionErrorClass(err))
		return
	}
	var oldestWait time.Duration
	if stats.OldestCreatedAt != nil && at.After(*stats.OldestCreatedAt) {
		oldestWait = at.Sub(*stats.OldestCreatedAt)
	}
	c.metrics.SetExecutionQueue(stats.Queued, oldestWait)
}

// SweepOnce recovers expired durable intents. Restores may requeue; running
// rows are terminalized by the store and are never replayed.
func (c *ExecutionCoordinator) SweepOnce(ctx context.Context) (state.ExecutionSweepResult, error) {
	if c == nil || c.store == nil {
		return state.ExecutionSweepResult{}, ErrExecutionCoordinatorNotWired
	}
	result, err := c.store.SweepExecutions(ctx, c.now().UTC(), c.config.SweepLimit)
	if c.metrics != nil {
		c.metrics.RecordExecutionSweep(err)
	}
	if err != nil {
		return state.ExecutionSweepResult{}, fmt.Errorf("sched: sweep executions: %w", err)
	}
	return result, nil
}

type executionLeaseSignal uint8

const (
	executionLeaseHealthy executionLeaseSignal = iota
	executionLeaseCancelled
	executionLeaseLost
)

func (c *ExecutionCoordinator) processClaim(parent context.Context, claim state.ExecutionClaim) error {
	if c.metrics != nil {
		c.metrics.RecordExecutionStarted(string(claim.Runtime))
		defer c.metrics.RecordExecutionFinished(string(claim.Runtime))
	}
	defer clear(claim.SealedPayload)
	workCtx, cancelWork := context.WithDeadline(parent, claim.DeadlineAt)
	defer cancelWork()
	monitorCtx, stopMonitor := context.WithCancel(parent)
	signals := make(chan executionLeaseSignal, 1)
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		c.monitorLease(monitorCtx, claim, cancelWork, signals)
	}()
	stopLeaseMonitor := func() executionLeaseSignal {
		stopMonitor()
		<-monitorDone
		return latestExecutionLeaseSignal(signals)
	}

	request := ExecutionRestoreRequest{
		Profile: claim.Profile.Normalized(),
		ID:      claim.ID, AccountID: claim.AccountID, Runtime: claim.Runtime,
		NetworkMode: claim.NetworkMode, Limits: claim.Limits, DeadlineAt: claim.DeadlineAt,
		OutboundIntegrationIDs: append([]string(nil), claim.OutboundIntegrationIDs...),
	}
	if len(claim.OutboundIntegrationIDs) != 0 && claim.LeaseToken != nil {
		request.LeaseToken = *claim.LeaseToken
	}
	restoreStarted := c.now()
	var resolveErr error
	if c.claimResolver != nil {
		request, resolveErr = c.claimResolver.ResolveExecutionClaim(workCtx, claim)
		c.observeExecutionPhase(claim.Runtime, "resolve", restoreStarted)
	}
	if resolveErr != nil {
		c.observeExecutionPhase(claim.Runtime, "restore", restoreStarted)
		c.recordExecutionFailure(claim.Runtime, "restore")
		signal := stopLeaseMonitor()
		if handled, err := c.finishInterrupted(parent, workCtx, claim, signal); handled {
			return err
		}
		c.log.Warn("schedd: execution claim resolution failed", "execution_id", claim.ID, "error_class", executionErrorClass(resolveErr))
		if errors.Is(resolveErr, ErrExecutionAccountInactive) {
			return c.complete(parent, claim, executionFailure(
				accountInactiveFailureCode, accountInactiveFailureMessage,
			), c.now().UTC())
		}
		return c.complete(parent, claim, executionFailure(
			"restore_failed", "execution environment could not be prepared",
		), c.now().UTC())
	}
	release, admitErr := c.admitExecution(workCtx, request)
	if admitErr != nil {
		c.observeExecutionPhase(claim.Runtime, "restore", restoreStarted)
		c.recordExecutionFailure(claim.Runtime, "restore")
		signal := stopLeaseMonitor()
		if handled, err := c.finishInterrupted(parent, workCtx, claim, signal); handled {
			return err
		}
		c.log.Warn("schedd: execution admission failed", "execution_id", claim.ID, "error_class", executionErrorClass(admitErr))
		return c.complete(parent, claim, executionFailure(
			"restore_failed", "execution environment could not be prepared",
		), c.now().UTC())
	}
	defer release()
	restoreStarted = c.now()
	session, restoreErr := c.backend.Restore(workCtx, request)
	c.observeExecutionPhase(claim.Runtime, "restore", restoreStarted)
	if restoreErr != nil || session == nil {
		c.recordExecutionFailure(claim.Runtime, "restore")
		signal := stopLeaseMonitor()
		if restoreErr == nil {
			restoreErr = errors.New("backend returned a nil execution session")
		}
		if handled, err := c.finishInterrupted(parent, workCtx, claim, signal); handled {
			return err
		}
		c.log.Warn("schedd: execution restore failed", "execution_id", claim.ID, "error_class", executionErrorClass(restoreErr))
		var problem *api.Problem
		if errors.As(restoreErr, &problem) && problem.Code == api.CodeCapacity {
			// The node is below its free-disk floor (amendment 15).
			return c.complete(parent, claim, executionFailure(
				"capacity_unavailable", "the platform has no room for the execution's disk right now; try again",
			), c.now().UTC())
		}
		return c.complete(parent, claim, executionFailure(
			"restore_failed", "execution environment could not be prepared",
		), c.now().UTC())
	}
	startPath := executionStartPath(request, session)
	c.observeExecutionRestore(claim.Runtime, startPath, restoreStarted)

	markAt := c.now().UTC()
	_, markErr := c.store.MarkExecutionRunningVia(parent, claim.ID, *claim.LeaseToken, startPath, markAt)
	if markErr != nil {
		destroyErr := c.destroy(parent, claim.ID, claim.Runtime, session)
		signal := stopLeaseMonitor()
		if destroyErr != nil {
			return destroyErr
		}
		if handled, err := c.finishInterrupted(parent, workCtx, claim, signal); handled {
			return err
		}
		return fmt.Errorf("sched: mark execution %s running: %w", claim.ID, markErr)
	}

	payload := ExecutionPayload{
		Sealed: append([]byte(nil), claim.SealedPayload...), KID: claim.PayloadKID,
	}
	executeStarted := c.now()
	var outputSink *executionOutputEventSink
	if eventStore, ok := c.store.(state.ExecutionEventStore); ok {
		outputSink = newExecutionOutputEventSink(eventStore, claim.AccountID, claim.ID, c.now)
	}
	var outputReceiver executionproto.OutputReceiver
	if outputSink != nil {
		outputReceiver = outputSink.Receive
	}
	var outcome ExecutionOutcome
	var executeErr error
	if outputReceiver != nil {
		if streamingSession, ok := session.(interface {
			ExecuteWithOutput(context.Context, ExecutionPayload, executionproto.OutputReceiver) (ExecutionOutcome, error)
		}); ok {
			outcome, executeErr = streamingSession.ExecuteWithOutput(workCtx, payload, outputReceiver)
		} else {
			outcome, executeErr = session.Execute(workCtx, payload)
		}
	} else {
		outcome, executeErr = session.Execute(workCtx, payload)
	}
	c.observeExecutionPhase(claim.Runtime, "execute", executeStarted)
	if executeErr != nil {
		c.recordExecutionFailure(claim.Runtime, "execute")
	}
	clear(payload.Sealed)
	if outputSink != nil && executeErr == nil {
		executeErr = outputSink.Flush(workCtx)
	}
	destroyErr := c.destroy(parent, claim.ID, claim.Runtime, session)
	signal := stopLeaseMonitor()
	if destroyErr != nil {
		return destroyErr
	}
	if handled, err := c.finishInterrupted(parent, workCtx, claim, signal); handled {
		return err
	}
	if executeErr != nil {
		c.log.Warn("schedd: execution transport failed", "execution_id", claim.ID, "error_class", executionErrorClass(executeErr))
		outcome = executionFailure("execution_transport_failed", "execution result channel closed unexpectedly")
	}
	if outputSink != nil && outputSink.Persisted() {
		outcome.OutputEventsPersisted = true
	}
	outcome = normalizeExecutionOutcome(outcome, claim.Limits.MaxOutputBytes)
	switch outcome.FailureCode {
	case "guest_protocol_error":
		c.recordExecutionFailure(claim.Runtime, "protocol")
	case "output_limit_exceeded":
		c.recordExecutionFailure(claim.Runtime, "output_limit")
	}
	return c.complete(parent, claim, outcome, c.now().UTC())
}

func (c *ExecutionCoordinator) monitorLease(ctx context.Context, claim state.ExecutionClaim, cancelWork context.CancelFunc, signals chan<- executionLeaseSignal) {
	ticker := time.NewTicker(c.config.LeaseRenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewedAt := c.now().UTC()
			err := c.store.RenewExecutionLease(ctx, claim.ID, *claim.LeaseToken, renewedAt, c.config.LeaseDuration)
			if err == nil {
				continue
			}
			signal := executionLeaseLost
			if errors.Is(err, state.ErrExecutionLeaseLost) {
				row, readErr := c.store.ExecutionByID(ctx, claim.AccountID, claim.ID)
				if readErr == nil && row.CancelRequested != nil && row.LeaseToken != nil && *row.LeaseToken == *claim.LeaseToken {
					signal = executionLeaseCancelled
				}
			}
			select {
			case signals <- signal:
			default:
			}
			cancelWork()
			return
		}
	}
}

func latestExecutionLeaseSignal(signals <-chan executionLeaseSignal) executionLeaseSignal {
	select {
	case signal := <-signals:
		return signal
	default:
		return executionLeaseHealthy
	}
}

// finishInterrupted reports whether normal backend result handling must stop.
// Cancellation is acknowledged after teardown. Deadline expiry is delegated
// to the durable sweeper because leases are capped at DeadlineAt.
func (c *ExecutionCoordinator) finishInterrupted(parent, workCtx context.Context, claim state.ExecutionClaim, signal executionLeaseSignal) (bool, error) {
	if parent.Err() != nil {
		return true, parent.Err()
	}
	if signal == executionLeaseCancelled {
		return true, c.complete(parent, claim, ExecutionOutcome{Status: api.ExecutionStatusCancelled}, c.now().UTC())
	}
	if errors.Is(workCtx.Err(), context.DeadlineExceeded) || !c.now().Before(claim.DeadlineAt) {
		sweepCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.FinalizeTimeout)
		defer cancel()
		_, err := c.SweepOnce(sweepCtx)
		return true, err
	}
	if signal == executionLeaseLost {
		c.recordExecutionFailure(claim.Runtime, "lease_lost")
		return true, state.ErrExecutionLeaseLost
	}
	return false, nil
}

func (c *ExecutionCoordinator) destroy(parent context.Context, executionID string, runtime api.ExecutionRuntime, session ExecutionSession) error {
	started := c.now()
	destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.DestroyTimeout)
	defer cancel()
	if err := session.Destroy(destroyCtx); err != nil {
		c.observeExecutionPhase(runtime, "teardown", started)
		c.recordExecutionFailure(runtime, "teardown")
		c.log.Error("schedd: execution teardown failed; terminal acknowledgement withheld", "execution_id", executionID, "error_class", executionErrorClass(err))
		return fmt.Errorf("sched: destroy execution %s: %w", executionID, err)
	}
	c.observeExecutionPhase(runtime, "teardown", started)
	return nil
}

func (c *ExecutionCoordinator) complete(parent context.Context, claim state.ExecutionClaim, outcome ExecutionOutcome, finishedAt time.Time) error {
	started := c.now()
	completeCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.FinalizeTimeout)
	defer cancel()
	params := completionParams(claim, outcome, finishedAt)
	_, err := c.store.CompleteExecution(completeCtx, params)
	if err == nil {
		c.observeExecutionPhase(claim.Runtime, "finalize", started)
		c.recordExecutionTerminal(claim.Runtime, outcome)
		return nil
	}
	// Cancellation can race a successful Execute after the last renewal.
	// Re-read the durable row and acknowledge it only with the same lease.
	if errors.Is(err, state.ErrExecutionInvalidTerminal) {
		row, readErr := c.store.ExecutionByID(completeCtx, claim.AccountID, claim.ID)
		if readErr == nil && row.CancelRequested != nil && row.LeaseToken != nil && *row.LeaseToken == *claim.LeaseToken {
			_, err = c.store.CompleteExecution(completeCtx, completionParams(
				claim, ExecutionOutcome{Status: api.ExecutionStatusCancelled}, c.now().UTC(),
			))
		}
	}
	if err != nil {
		c.observeExecutionPhase(claim.Runtime, "finalize", started)
		c.recordExecutionFailure(claim.Runtime, "finalize")
		return fmt.Errorf("sched: complete execution %s: %w", claim.ID, err)
	}
	c.observeExecutionPhase(claim.Runtime, "finalize", started)
	c.recordExecutionTerminal(claim.Runtime, ExecutionOutcome{Status: api.ExecutionStatusCancelled})
	return nil
}

func completionParams(claim state.ExecutionClaim, outcome ExecutionOutcome, finishedAt time.Time) state.CompleteExecutionParams {
	var failureCode, failureMessage *string
	if outcome.FailureCode != "" || outcome.FailureMessage != "" {
		failureCode = stringPointer(outcome.FailureCode)
		failureMessage = stringPointer(outcome.FailureMessage)
	}
	return state.CompleteExecutionParams{
		ResultValidation: api.CloneExecutionResultValidation(outcome.ResultValidation),
		ID:               claim.ID, LeaseToken: *claim.LeaseToken, Status: outcome.Status,
		Artifacts: api.CloneExecutionArtifacts(outcome.Artifacts), Result: append(json.RawMessage(nil), outcome.Result...), Stdout: outcome.Stdout, Stderr: outcome.Stderr,
		OutputTruncated: outcome.OutputTruncated, ExitCode: outcome.ExitCode,
		FailureCode: failureCode, FailureMessage: failureMessage, Usage: outcome.Usage, FinishedAt: finishedAt,
		OutputEventsPersisted: outcome.OutputEventsPersisted,
	}
}

func normalizeExecutionOutcome(outcome ExecutionOutcome, maxOutputBytes int) ExecutionOutcome {
	if err := outcome.ResultValidation.Validate(); err != nil || outcome.ResultValidation != nil && outcome.Status != api.ExecutionStatusSucceeded {
		return executionFailure("guest_protocol_error", "execution result validation is invalid")
	}
	if err := api.ValidateExecutionArtifacts(outcome.Artifacts); err != nil || (outcome.Status != api.ExecutionStatusSucceeded && len(outcome.Artifacts) != 0) {
		return executionFailure("guest_protocol_error", "execution guest returned invalid artifacts")
	}
	validStatus := outcome.Status == api.ExecutionStatusSucceeded || outcome.Status == api.ExecutionStatusFailed ||
		outcome.Status == api.ExecutionStatusTimedOut || outcome.Status == api.ExecutionStatusOutOfMemory
	if !validStatus || (outcome.Status == api.ExecutionStatusSucceeded && len(outcome.Result) != 0 && !json.Valid(outcome.Result)) ||
		(outcome.Status != api.ExecutionStatusSucceeded && len(outcome.Result) != 0) ||
		(outcome.ExitCode != nil && (*outcome.ExitCode < 0 || *outcome.ExitCode > 255)) ||
		outcome.Usage.WallTimeMS < 0 || outcome.Usage.CPUTimeMS < 0 || outcome.Usage.PeakMemoryMB < 0 {
		return executionFailure("guest_protocol_error", "execution guest returned an invalid result")
	}
	if len(outcome.Result)+len(outcome.Stdout)+len(outcome.Stderr)+api.ExecutionArtifactsOutputBytes(outcome.Artifacts) > maxOutputBytes {
		return executionFailure("output_limit_exceeded", "execution output exceeded the admitted byte limit")
	}
	if outcome.Status == api.ExecutionStatusSucceeded {
		outcome.FailureCode = ""
		outcome.FailureMessage = ""
		return outcome
	}
	if len(outcome.FailureCode) == 0 || len(outcome.FailureCode) > 64 || len(outcome.FailureMessage) == 0 || len(outcome.FailureMessage) > 4096 {
		return executionFailure("guest_protocol_error", "execution guest returned invalid failure detail")
	}
	return outcome
}

func executionFailure(code, message string) ExecutionOutcome {
	return ExecutionOutcome{Status: api.ExecutionStatusFailed, FailureCode: code, FailureMessage: message}
}

func stringPointer(value string) *string {
	copy := value
	return &copy
}

func (c *ExecutionCoordinator) runSweeper(ctx context.Context) {
	ticker := time.NewTicker(c.config.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := c.SweepOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
				c.log.Warn("schedd: execution recovery sweep failed", "error_class", executionErrorClass(err))
			}
			c.observeQueuePressure(ctx)
		}
	}
}

func waitExecutionInterval(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *ExecutionCoordinator) observeExecutionPhase(runtime api.ExecutionRuntime, phase string, started time.Time) {
	if c == nil || c.metrics == nil {
		return
	}
	c.metrics.ObserveExecutionPhase(string(runtime), phase, c.now().Sub(started))
}

// coldBootReporter is a session that knows its guest cold booted.
type coldBootReporter interface{ coldBooted() bool }

// executionStartPath is the start path a Run took: a template only when the
// claim resolver attached one and the session does not report a cold boot
// instead. The Run records it (ADR-171 amendment 6) and the restore histogram
// is labelled by it.
func executionStartPath(request ExecutionRestoreRequest, session ExecutionSession) api.ExecutionStartPath {
	if request.Snapshot.StorageKey == "" {
		return api.ExecutionStartPathColdBoot
	}
	if reporter, ok := session.(coldBootReporter); ok && reporter.coldBooted() {
		return api.ExecutionStartPathColdBoot
	}
	return api.ExecutionStartPathTemplate
}

// observeExecutionRestore records which start path a successful restore took.
func (c *ExecutionCoordinator) observeExecutionRestore(runtime api.ExecutionRuntime, path api.ExecutionStartPath, started time.Time) {
	if c == nil || c.metrics == nil {
		return
	}
	c.metrics.ObserveExecutionRestore(string(runtime), string(path), c.now().Sub(started))
}

func (c *ExecutionCoordinator) recordExecutionFailure(runtime api.ExecutionRuntime, reason string) {
	if c == nil || c.metrics == nil {
		return
	}
	c.metrics.RecordExecutionFailure(string(runtime), reason)
}

func (c *ExecutionCoordinator) recordExecutionTerminal(runtime api.ExecutionRuntime, outcome ExecutionOutcome) {
	if c == nil || c.metrics == nil {
		return
	}
	c.metrics.RecordExecutionTerminal(string(runtime), string(outcome.Status))
	outputBytes := len(outcome.Result) + len(outcome.Stdout) + len(outcome.Stderr) + api.ExecutionArtifactsOutputBytes(outcome.Artifacts)
	c.metrics.ObserveExecutionOutput(string(runtime), outputBytes)
}

// executionErrorClass is the only error detail allowed into execution logs.
// Backend errors can wrap protocol frames or other tenant-derived text, so
// retaining their Error() string would violate the disposable-run privacy
// boundary. Callers still return the original error to the worker for retry
// and diagnostics; logs receive this bounded classification instead.
func executionErrorClass(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, state.ErrExecutionLeaseLost):
		return "lease_lost"
	case errors.Is(err, ErrExecutionRuntimeArtifactsUnavailable):
		return "artifacts_unavailable"
	default:
		return "internal"
	}
}
