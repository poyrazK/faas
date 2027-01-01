package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// DefaultAppTaskDispatchConcurrency is how many tasks one schedd runs at
	// once. Each still passes the node's RAM admission; at 1, a single port
	// forward held up every customer's tasks and releases on its node (prod
	// hunt r154).
	// One of them is kept for release work (releaseWorkers).
	DefaultAppTaskDispatchConcurrency = 5
	MaxAppTaskDispatchConcurrency     = 32
	defaultAppTaskLeaseDuration       = 30 * time.Second
	defaultAppTaskLeaseRenewInterval  = 10 * time.Second
	defaultAppTaskPollInterval        = 200 * time.Millisecond
	defaultAppTaskSweepInterval       = time.Second
	defaultAppTaskRestoreTimeout      = 2 * time.Minute
	defaultAppTaskDestroyTimeout      = 10 * time.Second
	defaultAppTaskFinalizeTimeout     = 5 * time.Second
)

var ErrAppTaskCoordinatorNotWired = errors.New("sched: app task coordinator is not fully wired")

// AppTaskCoordinatorConfig controls scheduler mechanics. Enabled remains an
// exact opt-in so the coordinator can land before the vmmd adapter without
// claiming durable work that no runtime can execute.
type AppTaskCoordinatorConfig struct {
	Metrics *AppTaskMetrics
	Enabled bool
	Owner   string
	// NodeID scopes claims to apps this schedd's node owns or apps without an
	// owner (state.NodeScopedAppTaskClaimer). Empty claims any app. Wire
	// Engine.ClaimNodeID here, not the owner node id: the control plane's
	// schedd has no owner node, and an unscoped claim there took release
	// tasks of apps on compute nodes and failed them, because a developer
	// layer still uploading can be verified only from its own node's storage.
	NodeID             string
	MaxConcurrent      int
	LeaseDuration      time.Duration
	LeaseRenewInterval time.Duration
	PollInterval       time.Duration
	SweepInterval      time.Duration
	RestoreTimeout     time.Duration
	DestroyTimeout     time.Duration
	FinalizeTimeout    time.Duration
	AttachTimeout      time.Duration
}

// AppTaskRestoreRequest deliberately excludes the command. A backend may
// restore the pinned deployment and resolve its scoped runtime environment,
// but customer code cannot be dispatched before MarkAppTaskRunning wins.
type AppTaskRestoreRequest struct {
	LeaseToken      string
	ID              string
	AccountID       string
	AppID           string
	DeploymentID    string
	Kind            state.AppTaskKind
	DeploymentScope string
	ArtifactKey     string
	ImageDigest     string
}

// AppTaskExecuteRequest is handed to an already-restored session only after
// the durable running fence has been written.
type AppTaskExecuteRequest struct {
	Command        []string
	CommandShell   bool
	Timeout        time.Duration
	MaxOutputBytes int
	// Interactive is set for ADR-1037 sessions; output then goes to the
	// attached client and the outcome carries no output tails.
	Interactive *AppTaskAttachSpec
}

// appTaskNodeSession is implemented by sessions that know which node owns
// the task VM. Interactive tasks need it so gateways can reach that vmmd.
type appTaskNodeSession interface {
	NodeID() string
}

const (
	// DefaultAppTaskAttachTimeout is how long an interactive task VM waits
	// for its client after it starts running.
	DefaultAppTaskAttachTimeout = 60 * time.Second
	appTaskInteractiveSlack     = 10 * time.Second
)

// AppTaskOutcome is the bounded terminal projection returned by the runtime.
// The coordinator validates it before any value reaches durable state.
type AppTaskOutcome struct {
	Status          state.AppTaskStatus
	StdoutTail      string
	StderrTail      string
	OutputTruncated bool
	ExitCode        *int
	OutcomeCode     string
	FailureCode     string
	FailureMessage  string
	// DataAPIInspectionProtocol is set by the scheduler transport after a
	// successful versioned exchange; it is never read from guest output.
	DataAPIInspectionProtocol uint16
}

// AppTaskSession is one fresh deployment-attached VM. Execute must honor ctx
// cancellation and Destroy must be idempotent.
type AppTaskSession interface {
	Execute(context.Context, AppTaskExecuteRequest) (AppTaskOutcome, error)
	Destroy(context.Context) error
}

// AppTaskBackend restores a task VM without dispatching its command. If
// Restore returns an error it owns cleanup of any partial allocation.
type AppTaskBackend interface {
	Restore(context.Context, AppTaskRestoreRequest) (AppTaskSession, error)
}

// AppTaskCoordinator owns claim, restore, dispatch fencing, cancellation,
// teardown, and terminal acknowledgement for deployment-attached commands.
type AppTaskCoordinator struct {
	store state.AppTaskStore
	// attach reads ADR-1037 interactive records; nil when the store cannot
	// hold them, in which case no task is interactive.
	attach  state.AppTaskAttachStore
	backend AppTaskBackend
	config  AppTaskCoordinatorConfig
	log     *slog.Logger
	now     func() time.Time
}

func NewAppTaskCoordinator(store state.AppTaskStore, backend AppTaskBackend, config AppTaskCoordinatorConfig, log *slog.Logger) *AppTaskCoordinator {
	if log == nil {
		log = slog.Default()
	}
	attach, _ := store.(state.AppTaskAttachStore)
	return &AppTaskCoordinator{
		store: store, attach: attach, backend: backend, config: normalizeAppTaskCoordinatorConfig(config), log: log, now: time.Now,
	}
}

func normalizeAppTaskCoordinatorConfig(config AppTaskCoordinatorConfig) AppTaskCoordinatorConfig {
	config.Owner = strings.TrimSpace(config.Owner)
	if config.Owner == "" {
		config.Owner = "schedd"
	}
	if config.MaxConcurrent <= 0 {
		config.MaxConcurrent = DefaultAppTaskDispatchConcurrency
	}
	if config.MaxConcurrent > MaxAppTaskDispatchConcurrency {
		config.MaxConcurrent = MaxAppTaskDispatchConcurrency
	}
	if config.LeaseDuration <= 0 {
		config.LeaseDuration = defaultAppTaskLeaseDuration
	}
	if config.LeaseRenewInterval <= 0 || config.LeaseRenewInterval >= config.LeaseDuration {
		config.LeaseRenewInterval = config.LeaseDuration / 3
	}
	if config.LeaseRenewInterval <= 0 {
		config.LeaseRenewInterval = defaultAppTaskLeaseRenewInterval
	}
	if config.PollInterval <= 0 {
		config.PollInterval = defaultAppTaskPollInterval
	}
	if config.SweepInterval <= 0 {
		config.SweepInterval = defaultAppTaskSweepInterval
	}
	if config.RestoreTimeout <= 0 {
		config.RestoreTimeout = defaultAppTaskRestoreTimeout
	}
	if config.DestroyTimeout <= 0 {
		config.DestroyTimeout = defaultAppTaskDestroyTimeout
	}
	if config.FinalizeTimeout <= 0 {
		config.FinalizeTimeout = defaultAppTaskFinalizeTimeout
	}
	if config.AttachTimeout <= 0 {
		config.AttachTimeout = DefaultAppTaskAttachTimeout
	}
	return config
}

// Run performs recovery before starting a bounded worker pool and sweeper.
func (c *AppTaskCoordinator) Run(ctx context.Context) error {
	if c == nil || !c.config.Enabled {
		return nil
	}
	if c.store == nil || c.backend == nil {
		return ErrAppTaskCoordinatorNotWired
	}
	stopMetrics := c.config.Metrics.runnerStart(ctx)
	defer stopMetrics()
	if _, err := c.SweepOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
		c.log.Warn("schedd: app task initial recovery sweep failed", "error_class", appTaskErrorClass(err))
	}

	var workers sync.WaitGroup
	// Idle workers take turns to poll, so more workers do not mean more
	// claim queries against an empty queue.
	startWorkers := func(count int, claim appTaskClaim) {
		turn := make(chan struct{}, 1)
		workers.Add(count)
		for range count {
			go func() {
				defer workers.Done()
				c.runWorker(ctx, turn, claim)
			}()
		}
	}
	reserved := c.releaseWorkers()
	startWorkers(c.config.MaxConcurrent-reserved, c.claimNext)
	startWorkers(reserved, c.claimNextRelease)
	workers.Add(2)
	go func() {
		defer workers.Done()
		c.runSweeper(ctx)
	}()
	go func() {
		defer workers.Done()
		c.runPruner(ctx)
	}()
	<-ctx.Done()
	workers.Wait()
	return nil
}

// claimNext claims the next task this schedd may place. A node-scoped
// schedd claims only its own and unowned apps; any other node's app would be
// refused by placement after the claim.
func (c *AppTaskCoordinator) claimNext(ctx context.Context) (state.AppTask, error) {
	if claimer, ok := c.store.(state.NodeScopedAppTaskClaimer); ok && c.config.NodeID != "" {
		return claimer.ClaimNextAppTaskForNode(ctx, c.config.Owner, c.config.NodeID, c.now().UTC(), c.config.LeaseDuration)
	}
	return c.store.ClaimNextAppTask(ctx, c.config.Owner, c.now().UTC(), c.config.LeaseDuration)
}

// releaseWorkers is how many of the pool's workers take release commands and
// schema runs only, so other tasks never hold up a deploy. A pool of one
// shares it.
func (c *AppTaskCoordinator) releaseWorkers() int {
	if _, ok := c.store.(state.ReleaseAppTaskClaimer); !ok || c.config.MaxConcurrent < 2 {
		return 0
	}
	return 1
}

// claimNextRelease claims the next release command or schema run.
func (c *AppTaskCoordinator) claimNextRelease(ctx context.Context) (state.AppTask, error) {
	claimer, ok := c.store.(state.ReleaseAppTaskClaimer)
	if !ok {
		return state.AppTask{}, state.ErrNotFound
	}
	return claimer.ClaimNextReleaseAppTaskForNode(ctx, c.config.Owner, c.config.NodeID, c.now().UTC(), c.config.LeaseDuration)
}

type appTaskClaim func(context.Context) (state.AppTask, error)

// ProcessNext claims and fully handles at most one task.
func (c *AppTaskCoordinator) ProcessNext(ctx context.Context) (bool, error) {
	if c == nil || c.store == nil || c.backend == nil {
		return false, ErrAppTaskCoordinatorNotWired
	}
	task, claimed, err := c.claim(ctx, c.claimNext)
	if err != nil || !claimed {
		return false, err
	}
	return true, c.handle(ctx, task)
}

func (c *AppTaskCoordinator) claim(ctx context.Context, next appTaskClaim) (state.AppTask, bool, error) {
	task, err := next(ctx)
	c.config.Metrics.operation(ctx, "claim", err)
	if errors.Is(err, state.ErrNotFound) {
		return state.AppTask{}, false, nil
	}
	if err != nil {
		return state.AppTask{}, false, fmt.Errorf("sched: claim app task: %w", err)
	}
	return task, true, nil
}

func (c *AppTaskCoordinator) handle(ctx context.Context, task state.AppTask) error {
	releaseSlot := c.config.Metrics.slot()
	defer releaseSlot()
	if task.LeaseToken == nil || *task.LeaseToken == "" {
		return fmt.Errorf("sched: claimed app task %s without lease token", task.ID)
	}
	return c.processClaim(ctx, task)
}

// SweepOnce recovers expired restores and terminalizes expired running tasks.
func (c *AppTaskCoordinator) SweepOnce(ctx context.Context) (state.AppTaskSweepResult, error) {
	if c == nil || c.store == nil {
		return state.AppTaskSweepResult{}, ErrAppTaskCoordinatorNotWired
	}
	result, err := c.store.SweepExpiredAppTasks(ctx, c.now().UTC())
	c.config.Metrics.operation(ctx, "sweep", err)
	if err != nil {
		return state.AppTaskSweepResult{}, fmt.Errorf("sched: sweep app tasks: %w", err)
	}
	c.config.Metrics.swept(result)
	if err := c.quiescePromotionMigrations(ctx); err != nil {
		return result, err
	}
	return result, nil
}

type appTaskLeaseSignal uint8

const (
	appTaskLeaseHealthy appTaskLeaseSignal = iota
	appTaskLeaseCancelled
	appTaskLeaseLost
)

func (c *AppTaskCoordinator) processClaim(parent context.Context, task state.AppTask) error {
	// An interactive task must never run as a batch command, so a failed
	// lookup leaves the claim to expire and be replayed (restoring is safe
	// to replay).
	interactive, err := c.interactiveAttach(parent, task)
	c.config.Metrics.operation(parent, "attach_read", err)
	if err != nil {
		return fmt.Errorf("sched: load app task %s attach record: %w", task.ID, err)
	}
	workCtx, cancelWork := context.WithCancel(parent)
	defer cancelWork()
	monitorCtx, stopMonitor := context.WithCancel(parent)
	signals := make(chan appTaskLeaseSignal, 1)
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		c.monitorLease(monitorCtx, task, cancelWork, signals)
	}()
	stopLeaseMonitor := func() appTaskLeaseSignal {
		stopMonitor()
		<-monitorDone
		return latestAppTaskLeaseSignal(signals)
	}

	restoreCtx, cancelRestore := context.WithTimeout(workCtx, c.config.RestoreTimeout)
	session, restoreErr := c.backend.Restore(restoreCtx, AppTaskRestoreRequest{
		LeaseToken: *task.LeaseToken,
		ID:         task.ID, AccountID: task.AccountID, AppID: task.AppID,
		DeploymentID: task.DeploymentID, Kind: task.Kind, DeploymentScope: task.DeploymentScope,
		ArtifactKey: task.ArtifactKey, ImageDigest: task.ImageDigest,
	})
	restoreTimedOut := errors.Is(restoreCtx.Err(), context.DeadlineExceeded)
	restoreObservationErr := restoreErr
	if restoreObservationErr == nil && (session == nil || restoreTimedOut) {
		restoreObservationErr = errors.New("app task restore returned no usable session")
	}
	// Observe the call context before our own cancel; gRPC statuses need not
	// wrap context errors. The restore deadline remains a preparation error.
	c.config.Metrics.operation(restoreCtx, "restore", restoreObservationErr)
	cancelRestore()
	if restoreErr != nil || session == nil || restoreTimedOut {
		if restoreErr == nil && restoreTimedOut {
			restoreErr = context.DeadlineExceeded
		} else if restoreErr == nil && session == nil {
			restoreErr = errors.New("app task backend returned a nil session")
		}
		if session != nil {
			if err := c.destroy(parent, task.ID, session); err != nil {
				stopLeaseMonitor()
				return err
			}
		}
		signal := stopLeaseMonitor()
		if handled, err := c.finishInterrupted(parent, task, signal); handled {
			return err
		}
		code, message := "restore_failed", "app task environment could not be prepared"
		if errors.Is(restoreErr, state.ErrFinancialBudgetHeld) || errors.Is(restoreErr, ErrAppTaskSpendCap) {
			// No command was dispatched. Leave the restoring lease to the
			// normal safe replay sweep; the next claim remains budget- and
			// spend-cap-gated.
			return restoreErr
		}
		if errors.Is(restoreErr, ErrAppTaskNotOwner) {
			// No command was dispatched, and another node owns the app (its
			// owner changed after the claim). The sweep requeues the expired
			// restoring lease for the owner's schedd.
			c.log.Info("schedd: app task left for its owning node", "task_id", task.ID, "node_id", c.config.NodeID)
			return nil
		}
		if handled, err := c.deferForCapacity(parent, task, restoreErr); handled {
			return err
		}
		if restoreTimedOut {
			code, message = "restore_timeout", "app task environment preparation timed out"
		} else if customerCapacityProblem(restoreErr) != nil {
			code, message = appTaskCapacityFailureCode, appTaskCapacityFailureMessage
		} else if errors.Is(restoreErr, ErrAppTaskAccountInactive) {
			code, message = accountInactiveFailureCode, accountInactiveFailureMessage
		} else if errors.Is(restoreErr, state.ErrManagedPostgresAdmissionFenced) {
			code, message = appTaskCutoverFailureCode, appTaskCutoverFailureMessage
		}
		c.log.Warn("schedd: app task restore failed", "task_id", task.ID, "error_class", appTaskErrorClass(restoreErr),
			"stage", appTaskFailureStage(restoreErr), "grpc_code", appTaskGRPCCode(restoreErr))
		return c.complete(parent, task, appTaskFailure(state.AppTaskFailed, code, message), c.now().UTC())
	}

	startedAt := c.now().UTC()
	runningCtx := parent
	if task.Kind.ChangesSchema() {
		if restored, ok := session.(interface {
			releasePostgresBindings() state.ReleasePostgresBindings
		}); ok {
			runningCtx = state.WithReleaseTaskPostgresBindings(parent, restored.releasePostgresBindings())
		}
	}
	_, runningErr := c.store.MarkAppTaskRunning(runningCtx, task.ID, *task.LeaseToken, startedAt)
	c.config.Metrics.operation(parent, "running_fence", runningErr)
	if err := runningErr; err != nil {
		destroyErr := c.destroy(parent, task.ID, session)
		signal := stopLeaseMonitor()
		if destroyErr != nil {
			return destroyErr
		}
		if signal == appTaskLeaseHealthy && errors.Is(err, state.ErrAppTaskLeaseLost) {
			signal = c.currentLeaseSignal(parent, task)
		}
		if handled, interruptedErr := c.finishInterrupted(parent, task, signal); handled {
			return interruptedErr
		}
		if errors.Is(err, state.ErrManagedPostgresAdmissionFenced) {
			return c.complete(parent, task, appTaskFailure(state.AppTaskFailed, appTaskCutoverFailureCode, appTaskCutoverFailureMessage), c.now().UTC())
		}
		return fmt.Errorf("sched: mark app task %s running: %w", task.ID, err)
	}

	executeTimeout := time.Duration(task.TimeoutSeconds) * time.Second
	if interactive != nil {
		attachErr := c.recordAttachNode(parent, task, session)
		c.config.Metrics.operation(parent, "attach_route", attachErr)
		if err := attachErr; err != nil {
			destroyErr := c.destroy(parent, task.ID, session)
			signal := stopLeaseMonitor()
			if destroyErr != nil {
				return destroyErr
			}
			if handled, interruptedErr := c.finishInterrupted(parent, task, signal); handled {
				return interruptedErr
			}
			c.log.Warn("schedd: interactive app task could not be routed", "task_id", task.ID, "error_class", appTaskErrorClass(err))
			return c.complete(parent, task, appTaskFailure(state.AppTaskFailed, "attach_unroutable", "interactive session could not be routed to its VM"), c.now().UTC())
		}
		// vmmd first waits for the client, then runs the session for what
		// remains of the task timeout.
		executeTimeout += time.Duration(interactive.AttachTimeoutSeconds)*time.Second + appTaskInteractiveSlack
	}
	executeCtx, cancelExecute := context.WithTimeout(workCtx, executeTimeout)
	outcome, executeErr := c.executeTaskCommand(executeCtx, session, task, interactive)
	c.config.Metrics.operation(executeCtx, "execute", executeErr)
	executeTimedOut := errors.Is(executeCtx.Err(), context.DeadlineExceeded)
	cancelExecute()
	destroyErr := c.destroy(parent, task.ID, session)
	signal := stopLeaseMonitor()
	if destroyErr != nil {
		return destroyErr
	}
	if handled, err := c.finishInterrupted(parent, task, signal); handled {
		return err
	}
	if executeTimedOut {
		outcome = appTaskFailure(state.AppTaskTimedOut, "timeout", "app task command timed out")
	} else if executeErr != nil {
		c.log.Warn("schedd: app task execution transport failed", "task_id", task.ID, "error_class", appTaskErrorClass(executeErr))
		outcome = appTaskFailure(state.AppTaskFailed, "execution_transport_failed", "app task result channel closed unexpectedly")
	}
	outcome = normalizeAppTaskOutcome(outcome, task.MaxOutputBytes)
	return c.complete(parent, task, outcome, c.now().UTC())
}

// interactiveAttach returns the attach rendezvous of an interactive task, or
// nil for a batch task.
func (c *AppTaskCoordinator) interactiveAttach(ctx context.Context, task state.AppTask) (*AppTaskAttachSpec, error) {
	if c.attach == nil {
		return nil, nil
	}
	record, err := c.attach.AppTaskAttachByTask(ctx, task.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &AppTaskAttachSpec{
		TTY: record.TTY, TokenSHA256: append([]byte(nil), record.TokenSHA256...),
		AttachTimeoutSeconds: int(c.config.AttachTimeout / time.Second),
	}, nil
}

// recordAttachNode publishes which node's vmmd owns the running task VM.
func (c *AppTaskCoordinator) recordAttachNode(ctx context.Context, task state.AppTask, session AppTaskSession) error {
	nodeSession, ok := session.(appTaskNodeSession)
	if !ok || nodeSession.NodeID() == "" {
		return errors.New("app task session does not report its node")
	}
	return c.attach.RecordAppTaskAttachNode(ctx, task.ID, *task.LeaseToken, nodeSession.NodeID(), c.now().UTC())
}

func (c *AppTaskCoordinator) monitorLease(ctx context.Context, task state.AppTask, cancelWork context.CancelFunc, signals chan<- appTaskLeaseSignal) {
	ticker := time.NewTicker(c.config.LeaseRenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := c.store.RenewAppTaskLease(ctx, task.ID, *task.LeaseToken, c.now().UTC(), c.config.LeaseDuration)
			c.config.Metrics.operation(ctx, "renew", err)
			if err == nil {
				continue
			}
			signal := appTaskLeaseLost
			if errors.Is(err, state.ErrAppTaskLeaseLost) {
				signal = c.currentLeaseSignal(ctx, task)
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

func (c *AppTaskCoordinator) currentLeaseSignal(ctx context.Context, task state.AppTask) appTaskLeaseSignal {
	row, err := c.store.AppTaskByID(ctx, task.AccountID, task.AppID, task.ID)
	if err == nil && row.CancelRequested != nil && row.LeaseToken != nil && task.LeaseToken != nil && *row.LeaseToken == *task.LeaseToken {
		return appTaskLeaseCancelled
	}
	return appTaskLeaseLost
}

func latestAppTaskLeaseSignal(signals <-chan appTaskLeaseSignal) appTaskLeaseSignal {
	select {
	case signal := <-signals:
		return signal
	default:
		return appTaskLeaseHealthy
	}
}

func (c *AppTaskCoordinator) finishInterrupted(parent context.Context, task state.AppTask, signal appTaskLeaseSignal) (bool, error) {
	if parent.Err() != nil {
		return true, parent.Err()
	}
	switch signal {
	case appTaskLeaseCancelled:
		return true, c.complete(parent, task, AppTaskOutcome{Status: state.AppTaskCancelled}, c.now().UTC())
	case appTaskLeaseLost:
		return true, state.ErrAppTaskLeaseLost
	default:
		return false, nil
	}
}

func (c *AppTaskCoordinator) destroy(parent context.Context, taskID string, session AppTaskSession) error {
	destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.DestroyTimeout)
	defer cancel()
	err := session.Destroy(destroyCtx)
	c.config.Metrics.operation(destroyCtx, "destroy", err)
	if err != nil {
		c.log.Error("schedd: app task teardown failed; terminal acknowledgement withheld", "task_id", taskID, "error_class", appTaskErrorClass(err))
		return fmt.Errorf("sched: destroy app task %s: %w", taskID, err)
	}
	return nil
}

func (c *AppTaskCoordinator) complete(parent context.Context, task state.AppTask, outcome AppTaskOutcome, finishedAt time.Time) error {
	completeCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.FinalizeTimeout)
	defer cancel()
	params := appTaskCompletionParams(task, outcome, finishedAt)
	completed, err := c.store.CompleteAppTask(completeCtx, params)
	c.config.Metrics.operation(completeCtx, "complete", err)
	if errors.Is(err, state.ErrAppTaskCancellationPending) {
		completed, err = c.store.CompleteAppTask(completeCtx, appTaskCompletionParams(
			task, AppTaskOutcome{Status: state.AppTaskCancelled}, c.now().UTC(),
		))
		c.config.Metrics.operation(completeCtx, "complete", err)
	}
	if err != nil {
		return fmt.Errorf("sched: complete app task %s: %w", task.ID, err)
	}
	c.config.Metrics.completed(completed)
	return nil
}

func appTaskCompletionParams(task state.AppTask, outcome AppTaskOutcome, finishedAt time.Time) state.CompleteAppTaskParams {
	if task.Kind != state.AppTaskKindManual || task.FailureRules != nil || outcome.StdoutTail == "" {
		outcome.DataAPIInspectionProtocol = 0
	}
	var failureCode, failureMessage *string
	if outcome.FailureCode != "" || outcome.FailureMessage != "" {
		failureCode = stringPointer(outcome.FailureCode)
		failureMessage = stringPointer(outcome.FailureMessage)
	}
	return state.CompleteAppTaskParams{
		ID: task.ID, LeaseToken: *task.LeaseToken, Status: outcome.Status,
		StdoutTail: outcome.StdoutTail, StderrTail: outcome.StderrTail,
		OutputTruncated: outcome.OutputTruncated, ExitCode: outcome.ExitCode,
		FailureCode: failureCode, FailureMessage: failureMessage, FinishedAt: finishedAt,
		OutcomeCode:               outcome.OutcomeCode,
		DataAPIInspectionProtocol: outcome.DataAPIInspectionProtocol,
	}
}

func normalizeAppTaskOutcome(outcome AppTaskOutcome, maxOutputBytes int) AppTaskOutcome {
	validStatus := outcome.Status == state.AppTaskSucceeded || outcome.Status == state.AppTaskFailed || outcome.Status == state.AppTaskTimedOut
	validExit := outcome.ExitCode == nil || (*outcome.ExitCode >= 0 && *outcome.ExitCode <= 255)
	if !validStatus || !validExit || jobresult.ValidateOutcomeCode(outcome.OutcomeCode) != nil {
		return appTaskFailure(state.AppTaskFailed, "guest_protocol_error", "app task guest returned an invalid result")
	}
	if outcome.Status == state.AppTaskSucceeded {
		if outcome.ExitCode == nil || *outcome.ExitCode != 0 || outcome.FailureCode != "" || outcome.FailureMessage != "" {
			return appTaskFailure(state.AppTaskFailed, "guest_protocol_error", "app task guest returned an invalid success result")
		}
	} else if len(outcome.FailureCode) == 0 || len(outcome.FailureCode) > 64 || len(outcome.FailureMessage) == 0 || len(outcome.FailureMessage) > 4096 {
		return appTaskFailure(state.AppTaskFailed, "guest_protocol_error", "app task guest returned invalid failure detail")
	}
	outcome.StdoutTail, outcome.StderrTail, outcome.OutputTruncated = boundAppTaskOutput(
		outcome.StdoutTail, outcome.StderrTail, maxOutputBytes, outcome.OutputTruncated,
	)
	if outcome.Status != state.AppTaskSucceeded || outcome.OutputTruncated {
		outcome.DataAPIInspectionProtocol = 0
	}
	return outcome
}

func appTaskFailure(status state.AppTaskStatus, code, message string) AppTaskOutcome {
	return AppTaskOutcome{Status: status, FailureCode: code, FailureMessage: message}
}

func boundAppTaskOutput(stdout, stderr string, maxBytes int, alreadyTruncated bool) (string, string, bool) {
	stdout = strings.ToValidUTF8(stdout, "\uFFFD")
	stderr = strings.ToValidUTF8(stderr, "\uFFFD")
	if maxBytes < 0 {
		maxBytes = 0
	}
	if len(stdout)+len(stderr) <= maxBytes {
		return stdout, stderr, alreadyTruncated
	}
	stdoutBudget := maxBytes / 2
	stderrBudget := maxBytes - stdoutBudget
	if len(stdout) < stdoutBudget {
		stderrBudget += stdoutBudget - len(stdout)
		stdoutBudget = len(stdout)
	}
	if len(stderr) < stderrBudget {
		stdoutBudget += stderrBudget - len(stderr)
		stderrBudget = len(stderr)
	}
	return tailUTF8(stdout, stdoutBudget), tailUTF8(stderr, stderrBudget), true
}

func tailUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	start := len(value) - maxBytes
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:]
}

// runWorker polls only while it holds turn, and gives turn up once it has a
// task to run.
func (c *AppTaskCoordinator) runWorker(ctx context.Context, turn chan struct{}, next appTaskClaim) {
	report := func(err error) {
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, state.ErrAppTaskLeaseLost) {
			c.log.Warn("schedd: app task worker failed", "error_class", appTaskErrorClass(err))
		}
	}
	for ctx.Err() == nil {
		select {
		case turn <- struct{}{}:
		case <-ctx.Done():
			return
		}
		task, claimed, err := c.claim(ctx, next)
		report(err)
		if !claimed {
			waited := waitAppTaskInterval(ctx, c.config.PollInterval)
			<-turn
			if !waited {
				return
			}
			continue
		}
		<-turn
		if err := c.handle(ctx, task); err != nil {
			report(err)
			if !waitAppTaskInterval(ctx, c.config.PollInterval) {
				return
			}
		}
	}
}

func (c *AppTaskCoordinator) runSweeper(ctx context.Context) {
	ticker := time.NewTicker(c.config.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := c.SweepOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
				c.log.Warn("schedd: app task recovery sweep failed", "error_class", appTaskErrorClass(err))
			}
		}
	}
}

func waitAppTaskInterval(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// deferForCapacity returns a release command that node budgets refused
// (memory, guest vCPUs, CPU) to the queue for api.AppTaskCapacityRetryDelay
// instead of failing it, while api.AppTaskCapacityMaxWait has not passed since
// its first refusal (ADR-20261029103512 amendment 3). The refusal happens at
// placement, before a VM or a command exists, so placing it again is safe.
// handled is false when the caller should fail the task: another error, a
// task that is not a release, a store without the requeue, or a wait that is
// over. Other app tasks fail at once; an interactive session must not hang.
func (c *AppTaskCoordinator) deferForCapacity(ctx context.Context, task state.AppTask, restoreErr error) (bool, error) {
	if customerCapacityProblem(restoreErr) == nil || task.Kind != state.AppTaskKindRelease || task.LeaseToken == nil {
		return false, nil
	}
	deferrer, ok := c.store.(state.AppTaskCapacityDeferrer)
	if !ok {
		return false, nil
	}
	at := c.now().UTC()
	waitStartedAt, deferred, err := deferrer.DeferAppTaskForCapacity(ctx, task.ID, *task.LeaseToken, at,
		at.Add(api.AppTaskCapacityRetryDelay), api.AppTaskCapacityMaxWait)
	switch {
	case errors.Is(err, state.ErrAppTaskLeaseLost):
		// Cancelled or swept meanwhile; whoever holds the task now owns it.
		c.log.Info("schedd: app task lease lost while waiting for node capacity", "task_id", task.ID)
		return true, nil
	case err != nil:
		// The restoring lease stays; the sweep requeues it once it expires.
		return true, fmt.Errorf("defer app task %s for node capacity: %w", task.ID, err)
	case !deferred:
		return false, nil
	}
	c.log.Info("schedd: release command waits for node capacity", "task_id", task.ID,
		"retry_in", api.AppTaskCapacityRetryDelay, "waiting_since", waitStartedAt, "max_wait", api.AppTaskCapacityMaxWait)
	return true, nil
}

func appTaskErrorClass(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, state.ErrAppTaskLeaseLost):
		return "lease_lost"
	case customerCapacityProblem(err) != nil:
		return "capacity"
	default:
		return "internal"
	}
}
