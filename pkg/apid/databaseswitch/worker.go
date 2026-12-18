// Package databaseswitch runs rollbacks that restore the database
// (ADR-20261023181931). A switch restores the app's managed PostgreSQL
// database to before the releases it undoes, stages and verifies the app's
// credentials for the copy, fences and drains the app, makes the rollback
// target live, moves the bindings in one transaction and resumes the app.
// Any failure before that transaction aborts the switch and leaves the app
// serving the release it served before, on the source database.
package databaseswitch

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbmigration"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// Databases restores and reads managed PostgreSQL databases.
type Databases interface {
	Get(ctx context.Context, accountID, id string) (managedpostgres.Database, error)
	FindByName(ctx context.Context, accountID, name string) (managedpostgres.Database, error)
	Restore(ctx context.Context, r managedpostgres.RestoreDatabaseRequest) (managedpostgres.Database, error)
}

// Cutovers stages, verifies, fences, activates, resumes and cancels the
// switch's cutover.
type Cutovers interface {
	Prepare(ctx context.Context, r managedpostgres.PrepareCutoverRequest) (managedpostgres.Cutover, error)
	Get(ctx context.Context, account, id string) (managedpostgres.Cutover, error)
	Verify(ctx context.Context, account, id string) (managedpostgres.Cutover, error)
	Cancel(ctx context.Context, account, id string) (managedpostgres.Cutover, error)
	Fence(ctx context.Context, account, id string) (managedpostgres.CutoverAdmissionFence, error)
	Activate(ctx context.Context, a managedpostgres.CutoverActivation) (managedpostgres.ActivatedCutover, error)
	Resume(ctx context.Context, account, id string) error
	RevokeRetiredSources(ctx context.Context, account, id string) error
}

// MigrationTargets governs the fenced native subscriber during a live switch.
type MigrationTargets interface {
	SealMigrationTarget(context.Context, managedpostgres.Cutover, string) error
	OpenMigrationTarget(context.Context, string, string, string, string) error
	AbortMigrationTarget(context.Context, string, string, string, string) error
}

// Releases reads and moves the app's live release.
type Releases interface {
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
	PrepareDeploymentRollback(ctx context.Context, appID, targetDeploymentID string) (state.Deployment, error)
	MarkDeploymentLive(ctx context.Context, id string) error
	OwnsDatabaseSwitchPromotion(ctx context.Context, sw state.DatabaseSwitch) (bool, error)
}

// Event names a step an Observer records.
type Event string

const (
	EventFenced          Event = "fenced"
	EventReleaseSwitched Event = "release_switched"
	EventActivated       Event = "activated"
	EventCheckingHealth  Event = "checking_health"
	EventRecheckPassed   Event = "recheck_passed"
	EventRecheckFailed   Event = "recheck_failed"
	EventHealthFailed    Event = "health_failed"
	EventCompleted       Event = "completed"
	EventAborting        Event = "aborting"
	EventFailed          Event = "failed"
	EventCancelled       Event = "cancelled"
)

// Worker advances database switches.
type Worker struct {
	Store            state.DatabaseSwitchStore
	Drain            state.DatabaseSwitchDrainStore
	Databases        Databases
	Cutovers         Cutovers
	Releases         Releases
	MigrationTargets MigrationTargets
	// InvalidateSnapshots marks every snapshot of the app stale, so the first
	// wake after the switch cold-boots with the restored credentials.
	InvalidateSnapshots func(ctx context.Context, appID string) error
	// AppChanged tells the gateway and schedd that the app changed.
	AppChanged func(ctx context.Context, appID string)
	// Ownership scopes a step's managed PostgreSQL calls to the app's
	// organization, as the request that started the switch was; nil leaves
	// the account's own scope.
	Ownership func(ctx context.Context, sw state.DatabaseSwitch) (context.Context, error)
	// Observe records audit rows for a step; nil records nothing.
	Observe func(ctx context.Context, sw state.DatabaseSwitch, event Event)
	// Report feeds worker liveness metrics: true after each tick that could
	// claim its due switches, false after a tick that could not and after
	// each step that ended in a retry. nil reports nothing.
	Report func(ok bool, at time.Time)
	// ReleaseGuard rechecks, just before the switch makes its rollback
	// target live, the guards the rollback met when it was requested (the
	// pause, freezes and approvals a release that never served meets). It
	// returns a refusal, or an error when the guard cannot be read. Errors
	// retry without activating the target. nil checks nothing.
	ReleaseGuard func(ctx context.Context, sw state.DatabaseSwitch) (string, error)
	// PromoteRelease checks binding policy at each traffic write, including
	// compensation. The database cutover independently verifies the copy's
	// staged credentials before publishing them and lifting the app fence.
	PromoteRelease func(context.Context, state.DatabaseSwitch, string) error
	// CheckHealth observes normal traffic after activation and resume.
	// Health checks and their Observe and Report callbacks can overlap
	// across apps in the same batch.
	// Workers without a serving observer retain the legacy lifecycle.
	CheckHealth func(context.Context, state.DatabaseSwitch) HealthReport
	Log         *slog.Logger
	Now         func() time.Time
}

func (w *Worker) promoteRelease(ctx context.Context, sw state.DatabaseSwitch, id string) error {
	if _, err := w.currentLease(ctx, sw); err != nil {
		return err
	}
	ctx = state.WithDatabaseSwitchLease(ctx, sw)
	if w.PromoteRelease != nil {
		return w.PromoteRelease(ctx, sw, id)
	}
	return w.Releases.MarkDeploymentLive(ctx, id)
}

func (w *Worker) ownership(ctx context.Context, sw state.DatabaseSwitch) (context.Context, error) {
	if w.Ownership == nil {
		return ctx, nil
	}
	return w.Ownership(ctx, sw)
}

func (w *Worker) report(ok bool, at time.Time) {
	if w.Report != nil {
		w.Report(ok, at)
	}
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

func (w *Worker) log() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}

// Run polls lifecycle steps and serving verification independently. A slow
// database operation can hold its own lease without delaying other apps' probes.
func (w *Worker) Run(ctx context.Context) {
	checks := databaseSwitchChecks{active: make(chan struct{}, api.DatabaseSwitchBatch)}
	var verificationLoop sync.WaitGroup
	verificationLoop.Go(func() {
		defer checks.workers.Wait()
		pollSwitches(ctx, func() { w.startChecks(ctx, &checks) })
	})
	defer verificationLoop.Wait()
	pollSwitches(ctx, func() {
		w.advanceSteps(ctx, w.claim(ctx, api.DatabaseSwitchBatch, false))
	})
}

func pollSwitches(ctx context.Context, tick func()) {
	ticker := time.NewTicker(api.DatabaseSwitchCheckInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		tick()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Tick advances one batch from each queue and waits for them to finish.
func (w *Worker) Tick(ctx context.Context) {
	steps := w.claim(ctx, api.DatabaseSwitchBatch, false)
	checks := databaseSwitchChecks{active: make(chan struct{}, api.DatabaseSwitchBatch)}
	defer checks.workers.Wait()
	w.startChecks(ctx, &checks)
	w.advanceSteps(ctx, steps)
}

func (w *Worker) claim(ctx context.Context, limit int, verification bool) []state.DatabaseSwitch {
	claim, lease := w.Store.ClaimDueDatabaseSwitchSteps, api.DatabaseSwitchLease
	if verification {
		claim, lease = w.Store.ClaimDueDatabaseSwitchChecks, databaseSwitchCheckLease
	}
	now := w.now()
	due, err := claim(ctx, uuid.NewString(), now, now.Add(lease), limit)
	if err != nil {
		if ctx.Err() == nil {
			w.log().Warn("database switch: claim due work", "verification", verification, "err", err)
			w.report(false, now)
		}
		return nil
	}
	if !verification {
		w.report(true, now)
	}
	return due
}

func (w *Worker) advanceSteps(ctx context.Context, due []state.DatabaseSwitch) {
	for _, sw := range due {
		if ctx.Err() != nil {
			return
		}
		w.Advance(ctx, sw)
	}
}

type databaseSwitchChecks struct {
	active  chan struct{}
	workers sync.WaitGroup
}

func (w *Worker) startChecks(ctx context.Context, checks *databaseSwitchChecks) {
	available := cap(checks.active) - len(checks.active)
	if available == 0 {
		return
	}
	for _, sw := range w.claim(ctx, available, true) {
		checks.active <- struct{}{}
		checks.workers.Go(func() {
			defer func() { <-checks.active }()
			w.Advance(ctx, sw)
		})
	}
}

// Advance runs one step of a leased switch and saves the result.
func (w *Worker) Advance(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	leased, leaseErr := w.currentLease(ctx, sw)
	if leaseErr != nil {
		return sw
	}
	sw = leased
	saveCtx := ctx
	var next state.DatabaseSwitch
	checking := sw.CheckingHealth()
	if checking {
		var leaseUntil time.Time
		next, leaseUntil = w.checkHealthWithLease(ctx, sw)
		remaining := leaseUntil.Sub(w.now())
		if ctx.Err() != nil || remaining <= 0 {
			return sw
		}
		var cancel context.CancelFunc
		saveCtx, cancel = context.WithTimeout(ctx, remaining)
		defer cancel()
	} else {
		stepParent, cancel := context.WithTimeout(ctx, sw.LeaseUntil.Sub(w.now()))
		defer cancel()
		stepParent = state.WithDatabaseSwitchLease(stepParent, sw)
		if stepCtx, err := w.ownership(stepParent, sw); err != nil {
			w.log().Warn("database switch: app ownership", "switch", sw.ID, "app", sw.AppID, "err", err)
			next = w.retry(sw, errorCode(err))
		} else {
			next = w.step(stepCtx, sw)
		}
	}
	if next.LastErrorCode != "" && next.AttemptCount > sw.AttemptCount {
		w.report(false, w.now())
	}
	saved, err := w.Store.SaveDatabaseSwitch(saveCtx, next, w.now())
	if checking && err != nil && !errors.Is(err, state.ErrConflict) {
		if saveCtx.Err() == nil {
			// The token fences a retry if the first write committed or
			// another worker has already taken the lease.
			saved, err = w.Store.SaveDatabaseSwitch(saveCtx, next, w.now())
		}
		if err != nil {
			if committed, ok := w.committedVerification(ctx, next); ok {
				saved, err = committed, nil
			}
		}
	}
	if err != nil {
		w.log().Warn("database switch: save progress", "switch", sw.ID, "phase", next.Phase, "err", err)
		return next
	}
	if PublicPhase(saved) != PublicPhase(sw) {
		w.log().Info("database switch: phase", "switch", saved.ID, "app", saved.AppID, "from", PublicPhase(sw), "to", PublicPhase(saved),
			"failure", saved.FailureCode)
	}
	if w.Observe != nil {
		for _, event := range transitionEvents(sw, saved) {
			w.Observe(ctx, saved, event)
		}
	}
	return saved
}

// A terminal write releases the lease. If its reply was lost, confirm the
// exact result by reading the receipt before delivering its completion event.
func (w *Worker) committedVerification(ctx context.Context, next state.DatabaseSwitch) (state.DatabaseSwitch, bool) {
	if next.Verification == nil || next.Verification.Current == nil || next.Verification.Current.FinishedAt == nil {
		return state.DatabaseSwitch{}, false
	}
	run := next.Verification.Current
	if ctx.Err() != nil {
		return state.DatabaseSwitch{}, false
	}
	readCtx, cancel := context.WithTimeout(ctx, api.DatabaseSwitchCheckInterval)
	defer cancel()
	current, err := w.Store.DatabaseSwitch(readCtx, next.AccountID, next.ID)
	if err != nil || current.Phase != next.Phase || current.HealthStatus != next.HealthStatus ||
		current.LeaseToken != "" || current.Verification == nil || current.Verification.Current == nil {
		return state.DatabaseSwitch{}, false
	}
	saved := current.Verification.Current
	return current, saved.ID == run.ID && saved.Status == run.Status && saved.Code == run.Code &&
		saved.Rounds == run.Rounds && saved.StartedAt.Equal(run.StartedAt) &&
		saved.FinishedAt != nil && saved.FinishedAt.Equal(*run.FinishedAt)
}

// transitionEvents lists the steps a save recorded, in order.
func transitionEvents(before, after state.DatabaseSwitch) []Event {
	var events []Event
	if before.Phase == state.DatabaseSwitchCompleted && after.Verification != nil && after.Verification.Current != nil {
		switch after.Verification.Current.Status {
		case "passed":
			return []Event{EventRecheckPassed}
		case "failed":
			return []Event{EventRecheckFailed}
		}
	}
	if before.FencedAt == nil && after.FencedAt != nil {
		events = append(events, EventFenced)
	}
	if before.ReleaseSwitchedAt == nil && after.ReleaseSwitchedAt != nil {
		events = append(events, EventReleaseSwitched)
	}
	if before.ActivatedAt == nil && after.ActivatedAt != nil {
		events = append(events, EventActivated)
	}
	if before.HealthStatus != "checking" && after.HealthStatus == "checking" {
		events = append(events, EventCheckingHealth)
	}
	if before.Phase != after.Phase {
		switch after.Phase {
		case state.DatabaseSwitchCompleted:
			if after.HealthStatus == "failed" {
				events = append(events, EventHealthFailed)
			} else {
				events = append(events, EventCompleted)
			}
		case state.DatabaseSwitchAborting:
			events = append(events, EventAborting)
		case state.DatabaseSwitchFailed:
			events = append(events, EventFailed)
		case state.DatabaseSwitchCancelled:
			events = append(events, EventCancelled)
		}
	}
	return events
}

// Reserved restores already have a durable target before the first tick.
// Older switches and independent restores keep their previous behavior.
type reservedRecovery interface {
	CheckSwitchRecovery(context.Context, state.DatabaseSwitch) error
	ReleaseSwitchRecovery(context.Context, state.DatabaseSwitch) error
}

func (w *Worker) step(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	if sw.CancelRequestedAt != nil && state.DatabaseSwitchCancellable(sw.Phase) {
		return w.beginAbort(sw, codeCancelled, "Cancelled on request before the switch.")
	}
	if w.migrationActivationExpired(sw) && state.DatabaseSwitchCancellable(sw.Phase) {
		return w.abortExpiredMigration(sw)
	}
	if recovery, ok := w.Databases.(reservedRecovery); ok && !sw.KeepsRelease() && sw.TargetDatabaseID != "" &&
		(sw.Phase == state.DatabaseSwitchRestoring || sw.Phase == state.DatabaseSwitchStaging || sw.Phase == state.DatabaseSwitchFencing) {
		if err := recovery.CheckSwitchRecovery(ctx, sw); err != nil {
			if errors.Is(err, managedpostgres.ErrConflict) || errors.Is(err, managedpostgres.ErrNotFound) {
				return w.beginAbort(sw, api.CodeRestorePlanChanged, "The reserved database or its source changed after approval.")
			}
			return w.retry(sw, errorCode(err))
		}
	}
	switch sw.Phase {
	case state.DatabaseSwitchRestoring:
		return w.restore(ctx, sw)
	case state.DatabaseSwitchStaging:
		return w.stage(ctx, sw)
	case state.DatabaseSwitchVerifying:
		return w.verify(ctx, sw)
	case state.DatabaseSwitchFencing:
		return w.fence(ctx, sw)
	case state.DatabaseSwitchSettling:
		return w.settle(ctx, sw)
	case state.DatabaseSwitchDraining:
		return w.drain(ctx, sw)
	case state.DatabaseSwitchSwitching:
		return w.switchOver(ctx, sw)
	case state.DatabaseSwitchResuming:
		return w.resume(ctx, sw)
	case state.DatabaseSwitchAborting:
		return w.abort(ctx, sw)
	}
	return w.wait(sw)
}

// The request was recorded after verification. This bounds retries when the
// guest is unreachable; the guest checks the actual receipt timestamp.
func (w *Worker) migrationActivationExpired(sw state.DatabaseSwitch) bool {
	return sw.MigrationOperationID != "" && w.now().Sub(sw.CreatedAt) > dbmigration.ActivationReceiptMaxAge
}

func (w *Worker) abortExpiredMigration(sw state.DatabaseSwitch) state.DatabaseSwitch {
	return w.beginAbort(sw, "migration_receipt_expired", "The verification receipt expired. Verify the migration again before activating it.")
}

// Failure codes a switch can end with.
const (
	codeCancelled             = "cancelled"
	codeRestoreFailed         = "restore_failed"
	codeRestoreTimeout        = "restore_timeout"
	codeRestoreNameTaken      = "restore_name_taken"
	codeRestoreUnavailable    = "restore_unavailable"
	codeStagingFailed         = "staging_failed"
	codeVerificationFailed    = "verification_failed"
	codeFenceFailed           = "fence_failed"
	codeDrainBlocked          = "drain_blocked"
	codeDrainTimeout          = "drain_timeout"
	codeReleaseChanged        = "release_changed"
	codeReleaseSwitchFailed   = "release_switch_failed"
	codeActivationFailed      = "activation_failed"
	codeProvisioningClosed    = "provisioning_closed"
	codeCutoverCancelled      = "cutover_cancelled"
	maxTransientAttempts      = 30
	maxActivationAttempts     = 10
	transientBackoffCeiling   = time.Minute
	phaseUnfencedTimeoutLimit = api.DatabaseSwitchRestoreTimeout

	// codeDatabaseLimit: the copy does not fit inside the plan's database
	// limit, and a switch's copy never takes the restore slot.
	codeDatabaseLimit = "database_limit"
)

// wait keeps the phase and checks again after the worker cadence.
func (w *Worker) wait(sw state.DatabaseSwitch) state.DatabaseSwitch {
	sw.RetryAt = w.now().Add(api.DatabaseSwitchCheckInterval)
	return sw
}

// retry records a transient error and backs off; after too many attempts
// the switch aborts.
func (w *Worker) retry(sw state.DatabaseSwitch, code string) state.DatabaseSwitch {
	sw.AttemptCount++
	sw.LastErrorCode = code
	if sw.AttemptCount >= maxTransientAttempts {
		return w.beginAbort(sw, code, "Gave up after repeated errors.")
	}
	backoff := api.DatabaseSwitchCheckInterval << min(sw.AttemptCount, 4)
	sw.RetryAt = w.now().Add(min(backoff, transientBackoffCeiling))
	return sw
}

// advanceTo moves the switch to its next phase.
func (w *Worker) advanceTo(sw state.DatabaseSwitch, phase string) state.DatabaseSwitch {
	now := w.now()
	sw.Phase, sw.PhaseStartedAt, sw.RetryAt = phase, now, now
	sw.AttemptCount, sw.LastErrorCode = 0, ""
	return sw
}

// beginAbort starts the compensation that ends the switch failed or
// cancelled.
func (w *Worker) beginAbort(sw state.DatabaseSwitch, code, detail string) state.DatabaseSwitch {
	if sw.ActivatedAt != nil {
		// Past the activation transaction there is no way back; finish.
		sw.LastErrorCode = code
		return w.wait(sw)
	}
	sw = w.advanceTo(sw, state.DatabaseSwitchAborting)
	sw.FailureCode, sw.FailureDetail = code, truncateDetail(detail)
	return sw
}

func (w *Worker) finish(sw state.DatabaseSwitch, phase string) state.DatabaseSwitch {
	sw = w.advanceTo(sw, phase)
	at := w.now()
	sw.FinishedAt = &at
	return sw
}

func truncateDetail(detail string) string {
	if len(detail) > 500 {
		return detail[:500]
	}
	return detail
}

func errorCode(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "timeout"
	case errors.Is(err, managedpostgres.ErrProvisioningClosed):
		return codeProvisioningClosed
	case errors.Is(err, managedpostgres.ErrConflict), errors.Is(err, state.ErrConflict):
		return "conflict"
	case errors.Is(err, managedpostgres.ErrNotFound), errors.Is(err, state.ErrNotFound):
		return "not_found"
	case errors.Is(err, managedpostgres.ErrInvalid), errors.Is(err, state.ErrInvalidArgument):
		return "invalid"
	}
	return "unavailable"
}

// Recheck at each code mutation as a lease can expire during a guard/provider read.
func (w *Worker) currentLease(ctx context.Context, sw state.DatabaseSwitch) (state.DatabaseSwitch, error) {
	if err := ctx.Err(); err != nil {
		return state.DatabaseSwitch{}, err
	}
	current, err := w.Store.DatabaseSwitch(ctx, sw.AccountID, sw.ID)
	if err != nil {
		return current, err
	}
	if sw.LeaseToken == "" || current.LeaseToken != sw.LeaseToken || current.LeaseUntil == nil || !current.LeaseUntil.After(w.now()) || current.Phase != sw.Phase || !current.WorkPending() {
		return current, state.ErrDatabaseSwitchLeaseLost
	}
	return current, nil
}
func (w *Worker) prepareRelease(ctx context.Context, sw state.DatabaseSwitch, id, current string) (state.Deployment, error) {
	if _, err := w.currentLease(ctx, sw); err != nil {
		return state.Deployment{}, err
	}
	ctx = state.WithDatabaseSwitchLease(state.WithExpectedRollbackCurrent(ctx, current), sw)
	return w.Releases.PrepareDeploymentRollback(ctx, sw.AppID, id)
}
