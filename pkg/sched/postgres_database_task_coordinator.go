// adr: 20261204214006 — schedd runs a database task in a VM that belongs to
// the database: it claims the task, starts the VM under a lease, fences the
// run, waits for the attached script and records the outcome.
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

	"github.com/onebox-faas/faas/pkg/state"
)

// ErrPostgresDatabaseTaskCoordinatorNotWired reports a coordinator turned on
// without its store or backend.
var ErrPostgresDatabaseTaskCoordinatorNotWired = errors.New("sched: database task coordinator is not fully wired")

// PostgresDatabaseTaskStore is the store the coordinator needs.
type PostgresDatabaseTaskStore interface {
	state.PostgresDatabaseTaskStore
	state.PostgresDatabaseTaskLifecycleStore
}

// PostgresDatabaseTaskStartRequest asks for a task VM that belongs to a
// database (ADR-20261204214006 §5). The VM's one secret is the task's
// login, still sealed; the script reaches the VM only over the attach
// session, after the running fence.
type PostgresDatabaseTaskStartRequest struct {
	LeaseToken  string
	ID          string
	AccountID   string
	DatabaseID  string
	SealedLogin []byte
}

// PostgresDatabaseTaskExecuteRequest runs the built-in in a started VM. The
// VM waits for the attach client first, then runs for what remains.
type PostgresDatabaseTaskExecuteRequest struct {
	Command []string
	Timeout time.Duration
	Attach  AppTaskAttachSpec
}

// PostgresDatabaseTaskOutcome is the runtime's report of a finished task.
// The coordinator bounds it before it reaches the store.
type PostgresDatabaseTaskOutcome struct {
	Status         state.PostgresDatabaseTaskStatus
	ExitCode       *int
	FailureCode    string
	FailureMessage string
}

// PostgresDatabaseTaskSession is one started task VM. Execute honors ctx
// cancellation; Destroy is idempotent.
type PostgresDatabaseTaskSession interface {
	Execute(context.Context, PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error)
	Destroy(context.Context) error
}

// PostgresDatabaseTaskBackend starts task VMs. If Start fails it cleans up
// anything it allocated.
type PostgresDatabaseTaskBackend interface {
	Start(context.Context, PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error)
}

// PostgresDatabaseTaskCoordinatorConfig is the coordinator's mechanics.
// Enabled is an exact opt-in: schedd turns it on once a backend exists.
type PostgresDatabaseTaskCoordinatorConfig struct {
	Enabled            bool
	Owner              string
	MaxConcurrent      int
	LeaseDuration      time.Duration
	LeaseRenewInterval time.Duration
	PollInterval       time.Duration
	SweepInterval      time.Duration
	StartTimeout       time.Duration
	DestroyTimeout     time.Duration
	FinalizeTimeout    time.Duration
	AttachTimeout      time.Duration
}

func (c PostgresDatabaseTaskCoordinatorConfig) normalized() PostgresDatabaseTaskCoordinatorConfig {
	app := normalizeAppTaskCoordinatorConfig(AppTaskCoordinatorConfig{
		Owner: c.Owner, MaxConcurrent: c.MaxConcurrent, LeaseDuration: c.LeaseDuration, LeaseRenewInterval: c.LeaseRenewInterval,
		PollInterval: c.PollInterval, SweepInterval: c.SweepInterval, RestoreTimeout: c.StartTimeout,
		DestroyTimeout: c.DestroyTimeout, FinalizeTimeout: c.FinalizeTimeout, AttachTimeout: c.AttachTimeout,
	})
	return PostgresDatabaseTaskCoordinatorConfig{
		Enabled: c.Enabled, Owner: app.Owner, MaxConcurrent: app.MaxConcurrent, LeaseDuration: app.LeaseDuration,
		LeaseRenewInterval: app.LeaseRenewInterval, PollInterval: app.PollInterval, SweepInterval: app.SweepInterval,
		StartTimeout: app.RestoreTimeout, DestroyTimeout: app.DestroyTimeout, FinalizeTimeout: app.FinalizeTimeout,
		AttachTimeout: app.AttachTimeout,
	}
}

// PostgresDatabaseTaskCoordinator owns a database task from its claim to its
// outcome. It is the only writer of the task's status.
type PostgresDatabaseTaskCoordinator struct {
	store   PostgresDatabaseTaskStore
	backend PostgresDatabaseTaskBackend
	config  PostgresDatabaseTaskCoordinatorConfig
	log     *slog.Logger
	now     func() time.Time
	// executeSlack is the time past the script's timeout and the attach
	// wait that the VM gets to report before schedd stops waiting.
	executeSlack time.Duration
}

// NewPostgresDatabaseTaskCoordinator builds a coordinator; it does nothing
// until Run is called with Enabled set.
func NewPostgresDatabaseTaskCoordinator(store PostgresDatabaseTaskStore, backend PostgresDatabaseTaskBackend, config PostgresDatabaseTaskCoordinatorConfig, log *slog.Logger) *PostgresDatabaseTaskCoordinator {
	if log == nil {
		log = slog.Default()
	}
	return &PostgresDatabaseTaskCoordinator{store: store, backend: backend, config: config.normalized(), log: log, now: time.Now, executeSlack: appTaskInteractiveSlack}
}

// Run sweeps once to recover tasks a previous schedd left, then runs the
// workers and the sweeper until ctx ends.
func (c *PostgresDatabaseTaskCoordinator) Run(ctx context.Context) error {
	if c == nil || !c.config.Enabled {
		return nil
	}
	if c.store == nil || c.backend == nil {
		return ErrPostgresDatabaseTaskCoordinatorNotWired
	}
	if _, err := c.SweepOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
		c.log.Warn("schedd: database task initial recovery sweep failed", "error_class", appTaskErrorClass(err))
	}
	var workers sync.WaitGroup
	workers.Add(c.config.MaxConcurrent + 1)
	for range c.config.MaxConcurrent {
		go func() {
			defer workers.Done()
			c.runWorker(ctx)
		}()
	}
	go func() {
		defer workers.Done()
		c.runSweeper(ctx)
	}()
	<-ctx.Done()
	workers.Wait()
	return nil
}

// ProcessNext claims and fully handles at most one task.
func (c *PostgresDatabaseTaskCoordinator) ProcessNext(ctx context.Context) (bool, error) {
	if c == nil || c.store == nil || c.backend == nil {
		return false, ErrPostgresDatabaseTaskCoordinatorNotWired
	}
	claim, err := c.store.ClaimNextPostgresDatabaseTask(ctx, c.config.Owner, c.now().UTC(), c.config.LeaseDuration)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sched: claim database task: %w", err)
	}
	if claim.Task.LeaseToken == "" || len(claim.SealedLogin) == 0 {
		return true, fmt.Errorf("sched: claimed database task %s without a lease or a login", claim.Task.ID)
	}
	return true, c.processClaim(ctx, claim)
}

// SweepOnce recovers expired leases and fails tasks that can never run.
func (c *PostgresDatabaseTaskCoordinator) SweepOnce(ctx context.Context) (state.PostgresDatabaseTaskSweepResult, error) {
	if c == nil || c.store == nil {
		return state.PostgresDatabaseTaskSweepResult{}, ErrPostgresDatabaseTaskCoordinatorNotWired
	}
	result, err := c.store.SweepExpiredPostgresDatabaseTasks(ctx, c.now().UTC())
	if err != nil {
		return state.PostgresDatabaseTaskSweepResult{}, fmt.Errorf("sched: sweep database tasks: %w", err)
	}
	if result != (state.PostgresDatabaseTaskSweepResult{}) {
		c.log.Info("schedd: database task sweep", "requeued_starts", result.RequeuedStarts, "failed_runs", result.FailedRuns,
			"cancelled", result.Cancelled, "failed_without_login", result.FailedWithoutLogin)
	}
	return result, nil
}

// databaseTaskRun is one claimed task's lease monitor.
type databaseTaskRun struct {
	stop func() appTaskLeaseSignal
}

func (c *PostgresDatabaseTaskCoordinator) processClaim(parent context.Context, claim state.PostgresDatabaseTaskClaim) error {
	task := claim.Task
	workCtx, cancelWork := context.WithCancel(parent)
	defer cancelWork()
	run := c.monitor(parent, task, cancelWork)

	startCtx, cancelStart := context.WithTimeout(workCtx, c.config.StartTimeout)
	session, startErr := c.backend.Start(startCtx, PostgresDatabaseTaskStartRequest{
		LeaseToken: task.LeaseToken, ID: task.ID, AccountID: task.AccountID, DatabaseID: task.DatabaseID,
		SealedLogin: claim.SealedLogin,
	})
	startTimedOut := errors.Is(startCtx.Err(), context.DeadlineExceeded)
	cancelStart()
	if startErr != nil || session == nil || startTimedOut {
		return c.failStart(parent, task, run, session, startErr, startTimedOut)
	}

	if _, err := c.store.MarkPostgresDatabaseTaskRunning(parent, task.ID, task.LeaseToken, c.now().UTC()); err != nil {
		destroyErr := c.destroy(parent, task.ID, session)
		signal := run.stop()
		if destroyErr != nil {
			return destroyErr
		}
		if signal == appTaskLeaseHealthy && errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
			signal = c.currentLeaseSignal(parent, task)
		}
		if handled, interruptedErr := c.finishInterrupted(parent, task, signal); handled {
			return interruptedErr
		}
		return fmt.Errorf("sched: mark database task %s running: %w", task.ID, err)
	}

	attachTimeout := c.config.AttachTimeout
	executeCtx, cancelExecute := context.WithTimeout(workCtx, time.Duration(task.TimeoutSeconds)*time.Second+attachTimeout+c.executeSlack)
	outcome, executeErr := session.Execute(executeCtx, PostgresDatabaseTaskExecuteRequest{
		Command: task.Command(), Timeout: time.Duration(task.TimeoutSeconds) * time.Second,
		Attach: AppTaskAttachSpec{TokenSHA256: append([]byte(nil), task.AttachTokenSHA256[:]...), AttachTimeoutSeconds: int(attachTimeout / time.Second)},
	})
	executeTimedOut := errors.Is(executeCtx.Err(), context.DeadlineExceeded)
	cancelExecute()
	destroyErr := c.destroy(parent, task.ID, session)
	signal := run.stop()
	if destroyErr != nil {
		return destroyErr
	}
	if handled, err := c.finishInterrupted(parent, task, signal); handled {
		return err
	}
	switch {
	case executeTimedOut:
		outcome = databaseTaskFailure(state.PostgresDatabaseTaskTimedOut, "timeout", "the database task timed out")
	case executeErr != nil:
		c.log.Warn("schedd: database task execution transport failed", "task_id", task.ID, "error_class", appTaskErrorClass(executeErr))
		outcome = databaseTaskFailure(state.PostgresDatabaseTaskFailed, "execution_transport_failed", "the database task's result channel closed unexpectedly")
	}
	return c.complete(parent, task, normalizeDatabaseTaskOutcome(outcome))
}

// failStart handles a VM that could not be started. No script ran, but an
// interactive client is waiting, so the task fails rather than waits.
func (c *PostgresDatabaseTaskCoordinator) failStart(parent context.Context, task state.PostgresDatabaseTask, run databaseTaskRun, session PostgresDatabaseTaskSession, startErr error, timedOut bool) error {
	if session != nil {
		if err := c.destroy(parent, task.ID, session); err != nil {
			run.stop()
			return err
		}
	}
	signal := run.stop()
	if handled, err := c.finishInterrupted(parent, task, signal); handled {
		return err
	}
	code, message := "start_failed", "the database task's VM could not be started"
	switch {
	case timedOut:
		code, message = "start_timeout", "the database task's VM did not start in time"
	case errors.Is(startErr, ErrNoCapacity) || customerCapacityProblem(startErr) != nil:
		code, message = appTaskCapacityFailureCode, "no compute node had room for the database task's VM"
	}
	c.log.Warn("schedd: database task start failed", "task_id", task.ID, "error_class", appTaskErrorClass(startErr), "timed_out", timedOut)
	return c.complete(parent, task, databaseTaskFailure(state.PostgresDatabaseTaskFailed, code, message))
}

// monitor renews the lease until stopped. When a renewal fails it cancels
// the work and reports whether the task was cancelled or the lease lost.
func (c *PostgresDatabaseTaskCoordinator) monitor(parent context.Context, task state.PostgresDatabaseTask, cancelWork context.CancelFunc) databaseTaskRun {
	ctx, stop := context.WithCancel(parent)
	signals := make(chan appTaskLeaseSignal, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(c.config.LeaseRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			err := c.store.RenewPostgresDatabaseTaskLease(ctx, task.ID, task.LeaseToken, c.now().UTC(), c.config.LeaseDuration)
			if err == nil {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			signal := appTaskLeaseLost
			if errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
				signal = c.currentLeaseSignal(ctx, task)
			}
			signals <- signal
			cancelWork()
			return
		}
	}()
	return databaseTaskRun{stop: func() appTaskLeaseSignal {
		stop()
		<-done
		return latestAppTaskLeaseSignal(signals)
	}}
}

// currentLeaseSignal tells a cancelled task, still under this claim's
// lease, from a lease another schedd or the sweep took.
func (c *PostgresDatabaseTaskCoordinator) currentLeaseSignal(ctx context.Context, task state.PostgresDatabaseTask) appTaskLeaseSignal {
	row, err := c.store.PostgresDatabaseTaskByID(ctx, task.AccountID, task.DatabaseID, task.ID)
	if err == nil && row.CancelRequestedAt != nil && row.LeaseToken == task.LeaseToken {
		return appTaskLeaseCancelled
	}
	return appTaskLeaseLost
}

func (c *PostgresDatabaseTaskCoordinator) finishInterrupted(parent context.Context, task state.PostgresDatabaseTask, signal appTaskLeaseSignal) (bool, error) {
	if parent.Err() != nil {
		return true, parent.Err()
	}
	switch signal {
	case appTaskLeaseCancelled:
		return true, c.complete(parent, task, PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskCancelled})
	case appTaskLeaseLost:
		return true, state.ErrPostgresDatabaseTaskLeaseLost
	default:
		return false, nil
	}
}

// destroy tears the VM down. If it fails, the outcome is withheld: the lease
// runs out and the sweep records the task, so a VM that may still be alive
// never looks finished.
func (c *PostgresDatabaseTaskCoordinator) destroy(parent context.Context, taskID string, session PostgresDatabaseTaskSession) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.DestroyTimeout)
	defer cancel()
	if err := session.Destroy(ctx); err != nil {
		c.log.Error("schedd: database task teardown failed; outcome withheld", "task_id", taskID, "error_class", appTaskErrorClass(err))
		return fmt.Errorf("sched: destroy database task %s: %w", taskID, err)
	}
	return nil
}

func (c *PostgresDatabaseTaskCoordinator) complete(parent context.Context, task state.PostgresDatabaseTask, outcome PostgresDatabaseTaskOutcome) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), c.config.FinalizeTimeout)
	defer cancel()
	_, err := c.store.CompletePostgresDatabaseTask(ctx, state.CompletePostgresDatabaseTaskParams{
		ID: task.ID, LeaseToken: task.LeaseToken, Status: outcome.Status, ExitCode: outcome.ExitCode,
		FailureCode: outcome.FailureCode, FailureMessage: outcome.FailureMessage, FinishedAt: c.now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("sched: complete database task %s: %w", task.ID, err)
	}
	return nil
}

func databaseTaskFailure(status state.PostgresDatabaseTaskStatus, code, message string) PostgresDatabaseTaskOutcome {
	return PostgresDatabaseTaskOutcome{Status: status, FailureCode: code, FailureMessage: message}
}

// normalizeDatabaseTaskOutcome makes a runtime report fit the table's
// checks: a terminal status other than cancelled (only schedd cancels), a
// failure only on a failed or timed-out task and within its bounds, and an
// exit code from 0 to 255.
func normalizeDatabaseTaskOutcome(outcome PostgresDatabaseTaskOutcome) PostgresDatabaseTaskOutcome {
	switch outcome.Status {
	case state.PostgresDatabaseTaskSucceeded, state.PostgresDatabaseTaskFailed, state.PostgresDatabaseTaskTimedOut:
	default:
		return databaseTaskFailure(state.PostgresDatabaseTaskFailed, "invalid_outcome", "the database task's runtime reported an invalid outcome")
	}
	if outcome.ExitCode != nil && (*outcome.ExitCode < 0 || *outcome.ExitCode > 255) {
		outcome.ExitCode = nil
	}
	if outcome.Status == state.PostgresDatabaseTaskSucceeded {
		outcome.FailureCode, outcome.FailureMessage = "", ""
		return outcome
	}
	code := strings.TrimSpace(outcome.FailureCode)
	message := strings.TrimSpace(outcome.FailureMessage)
	if code == "" && message == "" {
		return outcome
	}
	if code == "" {
		code = "task_failed"
	}
	if message == "" {
		message = "the database task failed"
	}
	outcome.FailureCode = headUTF8(code, state.PostgresDatabaseTaskFailureCodeMaxBytes)
	outcome.FailureMessage = headUTF8(message, state.PostgresDatabaseTaskFailureMessageMaxBytes)
	return outcome
}

// headUTF8 keeps at most maxBytes of value without splitting a rune.
func headUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end]
}

func (c *PostgresDatabaseTaskCoordinator) runWorker(ctx context.Context) {
	for ctx.Err() == nil {
		processed, err := c.ProcessNext(ctx)
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
			c.log.Warn("schedd: database task worker failed", "error_class", appTaskErrorClass(err))
		}
		if processed && err == nil {
			continue
		}
		if !waitAppTaskInterval(ctx, c.config.PollInterval) {
			return
		}
	}
}

func (c *PostgresDatabaseTaskCoordinator) runSweeper(ctx context.Context) {
	ticker := time.NewTicker(c.config.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := c.SweepOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
				c.log.Warn("schedd: database task recovery sweep failed", "error_class", appTaskErrorClass(err))
			}
		}
	}
}
