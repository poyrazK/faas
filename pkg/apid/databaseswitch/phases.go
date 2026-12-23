package databaseswitch

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// restore starts the restore into a new database and waits until the copy is
// ready. A database already restored from the same source to the same point
// under the switch's name is reused.
func (w *Worker) restore(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	if sw.TargetDatabaseID == "" {
		// The copy becomes the app's database, so it must fit inside the
		// plan's limit: a restore slot's end would revoke its bindings
		// (ADR-20261031123259).
		target, err := w.Databases.Restore(ctx, managedpostgres.RestoreDatabaseRequest{
			AccountID: sw.AccountID, SourceDatabaseID: sw.SourceDatabaseID, Name: sw.TargetName, PointInTime: sw.RestorePoint, WithinLimit: true})
		switch {
		case err == nil:
			if !target.RestoreSlotUntil.IsZero() {
				return w.beginAbort(sw, codeDatabaseLimit, "The restored copy is temporary and cannot become the app's live database. Free room under the plan's database limit, then try again.")
			}
			sw.TargetDatabaseID = target.ID
		case errors.Is(err, managedpostgres.ErrQuotaExceeded):
			return w.beginAbort(sw, codeDatabaseLimit, "The restored copy does not fit inside the plan's database limit, and a switch's copy cannot use the restore slot because it becomes the app's database. "+
				"Delete a database you no longer need or upgrade the plan, then try again.")
		case errors.Is(err, managedpostgres.ErrProvisioningClosed):
			return w.beginAbort(sw, codeProvisioningClosed, "Managed PostgreSQL provisioning is not open for this account.")
		case errors.Is(err, managedpostgres.ErrInvalid):
			return w.beginAbort(sw, codeRestoreUnavailable, "The provider refused the restore; the restore point may be outside the database's restore window.")
		case errors.Is(err, managedpostgres.ErrConflict):
			if _, findErr := w.Databases.FindByName(ctx, sw.AccountID, sw.TargetName); findErr == nil {
				return w.beginAbort(sw, codeRestoreNameTaken, fmt.Sprintf("A database named %s exists and is not a restore of the source to %s.",
					sw.TargetName, sw.RestorePoint.Format("2006-01-02T15:04:05Z07:00")))
			}
			return w.retry(sw, "source_not_ready")
		default:
			return w.retry(sw, errorCode(err))
		}
	}
	target, err := w.Databases.Get(ctx, sw.AccountID, sw.TargetDatabaseID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	if !target.RestoreSlotUntil.IsZero() {
		return w.beginAbort(sw, codeDatabaseLimit, "The restored copy is temporary and cannot become the app's live database. Free room under the plan's database limit, then try again.")
	}
	switch target.State {
	case managedpostgres.StateReady:
		return w.advanceTo(sw, state.DatabaseSwitchStaging)
	case managedpostgres.StateFailed, managedpostgres.StateDeleting, managedpostgres.StateDeleted:
		return w.beginAbort(sw, codeRestoreFailed, fmt.Sprintf("The restored database is %s.", target.State))
	}
	if w.now().Sub(sw.PhaseStartedAt) > api.DatabaseSwitchRestoreTimeout {
		return w.beginAbort(sw, codeRestoreTimeout, "The restored database did not become ready in time.")
	}
	return w.wait(sw)
}

// stage prepares the cutover from the source to the copy for the app and
// scope. The cutover takes the switch's ID, so a retried request finds it.
func (w *Worker) stage(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	if sw.CutoverID == "" {
		c, err := w.Cutovers.Prepare(ctx, managedpostgres.PrepareCutoverRequest{ID: sw.ID, AccountID: sw.AccountID, AppID: sw.AppID,
			Scope: sw.Scope, SourceDatabaseID: sw.SourceDatabaseID, TargetDatabaseID: sw.TargetDatabaseID, ExpectedSourceHash: sw.ReviewedSourceHash})
		switch {
		case errors.Is(err, managedpostgres.ErrRestoreSwitchPlanChanged):
			return w.beginAbort(sw, "restore_switch_plan_changed", "The reviewed source or bindings changed. Preview the restore switch again.")
		case err == nil:
			if (sw.MigrationOperationID != "" || sw.ReviewedSourceHash != "") && c.ID != sw.ID {
				return w.beginAbort(sw, codeStagingFailed, "Another cutover already owns the app environment.")
			}
			sw.CutoverID = c.ID
		case errors.Is(err, managedpostgres.ErrProvisioningClosed):
			return w.beginAbort(sw, codeProvisioningClosed, "Managed PostgreSQL provisioning is not open for this account.")
		case errors.Is(err, managedpostgres.ErrConflict), errors.Is(err, managedpostgres.ErrInvalid), errors.Is(err, managedpostgres.ErrUnsupported):
			return w.beginAbort(sw, codeStagingFailed, "The app's bindings to the source database could not be staged on the copy: "+errorCode(err)+".")
		default:
			return w.retry(sw, errorCode(err))
		}
	}
	c, err := w.Cutovers.Get(ctx, sw.AccountID, sw.CutoverID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	if sw.MigrationOperationID != "" && (c.State == managedpostgres.CutoverPrepared ||
		c.State == managedpostgres.CutoverVerifying || c.State == managedpostgres.CutoverVerified) {
		if next, done := w.sealMigrationTarget(ctx, sw, c); !done {
			return next
		}
	}
	switch c.State {
	case managedpostgres.CutoverPrepared:
		if _, err := w.Cutovers.Verify(ctx, sw.AccountID, sw.CutoverID); err != nil {
			return w.retry(sw, errorCode(err))
		}
		return w.advanceTo(sw, state.DatabaseSwitchVerifying)
	case managedpostgres.CutoverVerifying, managedpostgres.CutoverVerified:
		return w.advanceTo(sw, state.DatabaseSwitchVerifying)
	case managedpostgres.CutoverCancelling, managedpostgres.CutoverCancelled:
		return w.beginAbort(sw, codeCutoverCancelled, "The cutover was cancelled.")
	}
	sw.LastErrorCode = c.LastErrorCode
	if w.now().Sub(sw.PhaseStartedAt) > phaseUnfencedTimeoutLimit {
		return w.beginAbort(sw, codeStagingFailed, "The copy's credentials were not staged in time.")
	}
	return w.wait(sw)
}

// verify waits for SQL verification of every staged credential.
func (w *Worker) verify(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	c, err := w.Cutovers.Get(ctx, sw.AccountID, sw.CutoverID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	switch c.State {
	case managedpostgres.CutoverVerified:
		if c.VerificationFresh(w.now()) {
			return w.advanceTo(sw, state.DatabaseSwitchFencing)
		}
		if _, err := w.Cutovers.Verify(ctx, sw.AccountID, sw.CutoverID); err != nil {
			return w.retry(sw, errorCode(err))
		}
	case managedpostgres.CutoverPrepared:
		if _, err := w.Cutovers.Verify(ctx, sw.AccountID, sw.CutoverID); err != nil {
			return w.retry(sw, errorCode(err))
		}
	case managedpostgres.CutoverCancelling, managedpostgres.CutoverCancelled:
		return w.beginAbort(sw, codeCutoverCancelled, "The cutover was cancelled.")
	}
	sw.LastErrorCode = c.LastErrorCode
	// A claim raises attempt_count before its probe runs and leaves the last
	// code in place, so a held lease means the attempt being counted has not
	// answered yet. ReleaseCutover restarts the count at the first refusal, so
	// it counts refusals in a row, not earlier unavailable attempts.
	if c.LastErrorCode == managedpostgres.CutoverCodeCredentialRefused && c.AttemptCount >= api.DatabaseSwitchCredentialRefusals && !c.LeaseUntil.After(w.now()) {
		return w.beginAbort(sw, codeVerificationFailed, refusedCredentialDetail(c))
	}
	if w.now().Sub(sw.PhaseStartedAt) > phaseUnfencedTimeoutLimit {
		return w.beginAbort(sw, codeVerificationFailed, "The copy's credentials could not be verified in time.")
	}
	return w.wait(sw)
}

// refusedCredentialDetail names the staged credential the verifier refused:
// the first one without verification evidence, as verifyClaim checks them in
// order. The refusal reason is in apid's "managed postgres cutover released"
// warning and secretd's refusal log, both keyed by the cutover ID.
func refusedCredentialDetail(c managedpostgres.Cutover) string {
	for _, m := range c.Credentials {
		if m.VerifiedAt.IsZero() {
			return fmt.Sprintf("The copy's %s credential (%s access) was refused by the credential verifier %d times; the app keeps serving its current database. Cutover %s.", m.EnvironmentKey, m.Access, c.AttemptCount, c.ID)
		}
	}
	return fmt.Sprintf("The copy's credentials were refused by the credential verifier %d times; the app keeps serving its current database. Cutover %s.", c.AttemptCount, c.ID)
}

// fence installs the app-wide admission fence. From here the app does not
// serve until the switch resumes it or aborts.
func (w *Worker) fence(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	c, err := w.Cutovers.Get(ctx, sw.AccountID, sw.CutoverID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	if c.State != managedpostgres.CutoverVerified || !c.VerificationFresh(w.now()) {
		if c.State == managedpostgres.CutoverVerified || c.State == managedpostgres.CutoverPrepared {
			if _, err := w.Cutovers.Verify(ctx, sw.AccountID, sw.CutoverID); err != nil {
				return w.retry(sw, errorCode(err))
			}
		}
		return w.advanceTo(sw, state.DatabaseSwitchVerifying)
	}
	// The app stops serving at the fence, so a drain that cannot finish is
	// refused before it (ADR-20261222135238).
	preview, err := w.Drain.PreviewDrainBlockers(ctx, sw.AppID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	if preview.Overflow {
		return w.beginAbort(sw, codeDrainBlocked, "The app has more instances than one drain can capture. The app keeps serving its current database.")
	}
	if preview.NodeGone > 0 {
		return w.beginAbort(sw, codeDrainBlocked, fmt.Sprintf(
			"%d old instances ran on a compute node that has been removed, so the switch cannot prove that they stopped. The app keeps serving its current database. Trying again does not help until their records expire, up to %d days after they stopped; contact support.",
			preview.NodeGone, int(api.DefaultInstanceRetention.Hours()/24)))
	}
	if preview.Unreachable > 0 {
		return w.beginAbort(sw, codeDrainBlocked, fmt.Sprintf(
			"%d instances are on a compute node that is down or under maintenance, so the switch could not stop them. The app keeps serving its current database; try again later.", preview.Unreachable))
	}
	f, err := w.Cutovers.Fence(ctx, sw.AccountID, sw.CutoverID)
	if errors.Is(err, managedpostgres.ErrRestoreSwitchPlanChanged) {
		return w.beginAbort(sw, "restore_switch_plan_changed", "The reviewed release, source or bindings changed. Preview the restore switch again.")
	}
	if errors.Is(err, managedpostgres.ErrConflict) {
		sw = w.retry(sw, "fence_conflict")
		if sw.AttemptCount >= 3 && sw.Phase == state.DatabaseSwitchFencing {
			return w.beginAbort(sw, codeFenceFailed, "The app could not be fenced: it is not active, or another operation holds it.")
		}
		return sw
	}
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	at := f.FencedAt.UTC()
	sw.FencedAt = &at
	return w.advanceTo(sw, state.DatabaseSwitchSettling)
}

// settle waits until no instance of the fenced app would block a drain:
// undispatched wakes, tasks and migrations finish or fail under the fence.
func (w *Worker) settle(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	preview, err := w.Drain.PreviewDrainBlockers(ctx, sw.AppID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	sw.Drain = state.DatabaseSwitchDrain{Pending: preview.Supported, Parked: preview.Parked, Blocked: preview.Blocking}
	if preview.Settled() {
		now := w.now()
		sw.DrainRequestedAt = &now
		return w.advanceTo(sw, state.DatabaseSwitchDraining)
	}
	if w.now().Sub(sw.PhaseStartedAt) > api.DatabaseSwitchSettleTimeout {
		if preview.Overflow {
			return w.beginAbort(sw, codeDrainBlocked, "The app has more instances than one drain can capture.")
		}
		return w.beginAbort(sw, codeDrainBlocked, fmt.Sprintf(
			"%d instances could not be drained (frozen, starting, migrating, or a running task).", preview.Blocking))
	}
	return w.wait(sw)
}

// drain waits for schedd to capture the plan and retire every member.
func (w *Worker) drain(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	plan, found, err := w.Drain.DrainPlanForCutover(ctx, sw.CutoverID, sw.AppID, *sw.FencedAt)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	if found {
		sw.Drain = drainCounts(plan)
		if managedpostgres.RollbackDrainComplete(plan) {
			return w.advanceTo(sw, state.DatabaseSwitchSwitching)
		}
		if sw.Drain.Blocked > 0 || drainPlanBlocked(plan) {
			return w.beginAbort(sw, codeDrainBlocked, fmt.Sprintf("The drain cannot retire %d instances.", max(sw.Drain.Blocked, 1)))
		}
	}
	if w.now().Sub(sw.PhaseStartedAt) > api.DatabaseSwitchDrainTimeout {
		if !found {
			return w.beginAbort(sw, codeDrainTimeout, "The scheduler did not capture the app's instances; drains need the app's node to reach the control-plane database.")
		}
		return w.beginAbort(sw, codeDrainTimeout, "The app's instances were not retired in time.")
	}
	return w.wait(sw)
}

func drainCounts(plan state.ManagedPostgresDrainPlan) state.DatabaseSwitchDrain {
	var d state.DatabaseSwitchDrain
	for _, m := range plan.Members {
		switch {
		case m.State == "retired":
			d.Retired++
		case m.BlockerCode == "parked_instance_unproven":
			d.Parked++
		case m.State == "pending":
			d.Pending++
		default:
			d.Blocked++
		}
	}
	return d
}

func drainPlanBlocked(plan state.ManagedPostgresDrainPlan) bool {
	for _, b := range plan.Blockers {
		if b != "inventory_empty" {
			return true
		}
	}
	return false
}

// switchOver makes the target the live release, then moves the bindings in
// the activation transaction. Before that commit everything is undone by an
// abort; after it there is no way back.
func (w *Worker) switchOver(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	if sw.ReleaseSwitchedAt == nil {
		return w.switchRelease(ctx, sw)
	}
	c, err := w.Cutovers.Get(ctx, sw.AccountID, sw.CutoverID)
	if err != nil {
		return w.retry(sw, errorCode(err))
	}
	if c.State == managedpostgres.CutoverActivated {
		return w.activated(sw)
	}
	if !sw.KeepsRelease() {
		owns, err := w.Releases.OwnsDatabaseSwitchPromotion(ctx, sw)
		if err != nil {
			return w.retry(sw, errorCode(err))
		}
		if !owns {
			return w.beginAbort(sw, codeReleaseChanged, "The database switch no longer owns the serving release.")
		}
	}
	if w.migrationActivationExpired(sw) {
		return w.abortExpiredMigration(sw)
	}
	if c.State == managedpostgres.CutoverVerifying || (c.State == managedpostgres.CutoverVerified && !c.VerificationFresh(w.now())) {
		if c.State == managedpostgres.CutoverVerified {
			if _, err := w.Cutovers.Verify(ctx, sw.AccountID, sw.CutoverID); err != nil {
				return w.retry(sw, errorCode(err))
			}
		}
		return w.wait(sw)
	}
	if sw.MigrationOperationID != "" {
		if next, done := w.sealMigrationTarget(ctx, sw, c); !done {
			return next
		}
	}
	_, err = w.Cutovers.Activate(ctx, managedpostgres.CutoverActivation{AccountID: sw.AccountID, CutoverID: sw.CutoverID,
		FencedAt: *sw.FencedAt, LiveDeploymentID: sw.TargetDeploymentID, Now: w.now()})
	switch code := managedpostgres.ActivationBlockedCode(err); {
	case err == nil:
		return w.activated(sw)
	case code == managedpostgres.ActivationVerificationStale:
		if _, err := w.Cutovers.Verify(ctx, sw.AccountID, sw.CutoverID); err != nil {
			return w.retry(sw, errorCode(err))
		}
		return w.wait(sw)
	case code != "":
		return w.beginAbort(sw, codeActivationFailed, "The bindings could not be switched: "+code+".")
	}
	sw.AttemptCount++
	sw.LastErrorCode = errorCode(err)
	if sw.AttemptCount >= maxActivationAttempts {
		return w.beginAbort(sw, codeActivationFailed, "The bindings could not be switched after repeated errors.")
	}
	sw.RetryAt = w.now().Add(api.DatabaseSwitchCheckInterval)
	return sw
}

func (w *Worker) sealMigrationTarget(ctx context.Context, sw state.DatabaseSwitch, c managedpostgres.Cutover) (state.DatabaseSwitch, bool) {
	if w.MigrationTargets == nil {
		return w.beginAbort(sw, "migration_seal_unavailable", "The native target cannot be sealed on this platform."), false
	}
	if _, err := w.currentLease(ctx, sw); err != nil {
		return sw, false
	}
	if err := w.MigrationTargets.SealMigrationTarget(ctx, c, sw.MigrationOperationID); err != nil {
		if errors.Is(err, managedpostgres.ErrUnsupported) || errors.Is(err, managedpostgres.ErrConflict) || errors.Is(err, managedpostgres.ErrInvalid) {
			return w.beginAbort(sw, "migration_seal_refused", "The source endpoint, verification receipt, or native target could not be matched. Keep source writers paused and check migration status."), false
		}
		return w.retry(sw, "migration_seal_"+errorCode(err)), false
	}
	return sw, true
}

func (w *Worker) activated(sw state.DatabaseSwitch) state.DatabaseSwitch {
	at := w.now()
	sw.ActivatedAt = &at
	return w.advanceTo(sw, state.DatabaseSwitchResuming)
}

// switchRelease makes the target live while the app is fenced. It checks
// that the release recorded at request time still serves. A switch that
// keeps its release targets that release, so it only checks.
func (w *Worker) switchRelease(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	live, err := w.Releases.LiveDeploymentForScope(ctx, sw.AppID, sw.Scope)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return w.retry(sw, errorCode(err))
	}
	if live.ID != sw.TargetDeploymentID {
		if live.ID != sw.FromDeploymentID {
			return w.beginAbort(sw, codeReleaseChanged, "Another release started serving after the switch was requested.")
		}
		target, err := w.Releases.DeploymentByID(ctx, sw.TargetDeploymentID)
		if err != nil {
			return w.retry(sw, errorCode(err))
		}
		// The restore can take long enough for a pause, a freeze or an
		// approval change to begin after the request was checked
		// (ADR-20261023181931 amendment 2).
		if w.ReleaseGuard != nil {
			refused, err := w.ReleaseGuard(ctx, sw)
			if err != nil {
				return w.retry(sw, "release_guard_unavailable")
			}
			if refused != "" {
				return w.beginAbort(sw, codeReleaseSwitchFailed, refused)
			}
		}
		if target.Status == state.DeploySuperseded || (target.Status == state.DeployLive && target.TrafficPercent == 0) {
			if _, err := w.prepareRelease(ctx, sw, sw.TargetDeploymentID, sw.FromDeploymentID); err != nil {
				return w.beginAbort(sw, codeReleaseSwitchFailed, "The rollback target could not be prepared: "+errorCode(err)+".")
			}
		}
		if err := w.promoteRelease(ctx, sw, sw.TargetDeploymentID); err != nil {
			switch {
			case errors.Is(err, state.ErrDatabaseSwitchReviewChanged):
				return w.beginAbort(sw, api.CodeRestorePlanChanged, "The migration history changed after approval. Review a new restore plan.")
			case errors.Is(err, state.ErrDatabaseSwitchPromotionChanged):
				return w.beginAbort(sw, codeReleaseChanged, "Another release started serving after the switch was requested.")
			default:
				return w.beginAbort(sw, codeReleaseSwitchFailed, "The rollback target could not be made live: "+errorCode(err)+".")
			}
		}
	} else if !sw.KeepsRelease() {
		// Only our own promotion can be resumed after a lost checkpoint.
		owns, err := w.Releases.OwnsDatabaseSwitchPromotion(ctx, sw)
		if err != nil {
			return w.retry(sw, errorCode(err))
		}
		if !owns {
			return w.beginAbort(sw, codeReleaseChanged, "The rollback target was promoted by another operation.")
		}
	}
	at := w.now()
	sw.ReleaseSwitchedAt = &at
	sw.AttemptCount, sw.LastErrorCode = 0, ""
	sw.RetryAt = at
	return sw
}

// resume invalidates the app's snapshots and lifts admission fences. A
// migration also revokes its retired credentials before opening the target.
// Every step is idempotent, so a crash or a provider error repeats them.
func (w *Worker) resume(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	if sw.MigrationOperationID != "" {
		if _, err := w.currentLease(ctx, sw); err != nil {
			return sw
		}
		if w.MigrationTargets == nil {
			return w.retry(sw, "migration_open_unavailable")
		}
		// After the durable binding switch, revoke the retired source
		// credentials before lifting either target or app admission.
		if err := w.Cutovers.RevokeRetiredSources(ctx, sw.AccountID, sw.CutoverID); err != nil {
			return w.retry(sw, "source_revoke_"+errorCode(err))
		}
		if err := w.MigrationTargets.OpenMigrationTarget(ctx, sw.AccountID, sw.CutoverID, sw.TargetDatabaseID, sw.MigrationOperationID); err != nil {
			return w.retry(sw, "migration_open_"+errorCode(err))
		}
	}
	if w.InvalidateSnapshots != nil {
		if err := w.InvalidateSnapshots(ctx, sw.AppID); err != nil {
			return w.retry(sw, errorCode(err))
		}
	}
	if err := w.Cutovers.Resume(ctx, sw.AccountID, sw.CutoverID); err != nil {
		return w.retry(sw, errorCode(err))
	}
	if w.AppChanged != nil && sw.LastErrorCode == "" {
		w.AppChanged(ctx, sw.AppID)
	}
	if sw.MigrationOperationID != "" {
		return w.finish(sw, state.DatabaseSwitchCompleted)
	}
	if err := w.Cutovers.RevokeRetiredSources(ctx, sw.AccountID, sw.CutoverID); err != nil {
		// The app serves; only the old credentials wait. Keep retrying.
		sw.AttemptCount++
		sw.LastErrorCode = "source_revoke_" + errorCode(err)
		sw.RetryAt = w.now().Add(min(api.DatabaseSwitchCheckInterval<<min(sw.AttemptCount, 4), transientBackoffCeiling))
		return sw
	}
	sw.LastErrorCode = ""
	if !sw.KeepsRelease() && w.CheckHealth != nil {
		// Save the start of the observation window before making any
		// requests. A new worker must not repeat resume or restart the clock.
		sw.HealthStatus = "checking"
		sw = w.advanceTo(sw, state.DatabaseSwitchResuming)
		startVerification(&sw)
		return sw
	}
	return w.finish(sw, state.DatabaseSwitchCompleted)
}

// abort undoes everything done before the activation transaction: it makes
// the previous release live again if the target was switched in, then
// cancels the cutover, whose cancellation revokes the staged credentials and
// lifts the fence and the pins. Only a new copy owned by this rollback
// is eligible for cleanup after compensation.
//
// An activation that committed first wins: the bindings already point at the
// copy, so the switch finishes with the target live. The cutover is read
// before the release is touched, and cancelling matches no activated
// cutover, so an activation that commits between that read and the release
// rollback makes the next attempt put the target back while the fence holds.
func (w *Worker) abort(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	var c managedpostgres.Cutover
	var cutoverErr error
	cutoverID := sw.CutoverID
	recoveringCutover := cutoverID == "" && sw.TargetDatabaseID != "" && (sw.MigrationOperationID != "" || !sw.KeepsRelease())
	if recoveringCutover {
		// Preparation may commit before the switch saves its cutover ID.
		// Recover the exact match before trying to remove a pinned target.
		cutoverID = sw.ID
	}
	if cutoverID != "" {
		c, cutoverErr = w.Cutovers.Get(ctx, sw.AccountID, cutoverID)
		if cutoverErr != nil && !errors.Is(cutoverErr, managedpostgres.ErrNotFound) {
			return w.retry(sw, errorCode(cutoverErr))
		}
		if recoveringCutover && cutoverErr == nil && c.ID == sw.ID && c.AccountID == sw.AccountID &&
			c.AppID == sw.AppID && c.Scope == sw.Scope && c.Source.ID == sw.SourceDatabaseID && c.Target.ID == sw.TargetDatabaseID {
			sw.CutoverID = c.ID
		}
		if sw.CutoverID != "" && cutoverErr == nil && c.State == managedpostgres.CutoverActivated {
			if err := w.restoreTarget(ctx, sw); err != nil {
				return w.retry(sw, errorCode(err))
			}
			sw.FailureCode, sw.FailureDetail = "", ""
			return w.activated(sw)
		}
	}
	// Compensate only this switch's promotion, even if its progress save was lost.
	if sw.FencedAt != nil && sw.FromDeploymentID != "" && !sw.KeepsRelease() {
		owns, err := w.Releases.OwnsDatabaseSwitchPromotion(ctx, sw)
		if err != nil {
			return w.retry(sw, errorCode(err))
		}
		if owns {
			if _, err := w.prepareRelease(ctx, sw, sw.FromDeploymentID, sw.TargetDeploymentID); err != nil &&
				!errors.Is(err, state.ErrRollbackTargetAlreadyLive) {
				return w.retry(sw, errorCode(err))
			}
			if err := w.promoteRelease(ctx, sw, sw.FromDeploymentID); err != nil &&
				!errors.Is(err, state.ErrDatabaseSwitchPromotionChanged) {
				return w.retry(sw, errorCode(err))
			}
		}
	}
	if sw.CutoverID != "" && cutoverErr == nil && c.State != managedpostgres.CutoverCancelled {
		if c.State != managedpostgres.CutoverCancelling {
			if _, err := w.Cutovers.Cancel(ctx, sw.AccountID, sw.CutoverID); err != nil {
				if errors.Is(err, managedpostgres.ErrDatabaseSwitchReleaseStillServing) {
					sw.LastErrorCode = "release_reconciliation_required"
					sw.FailureDetail = "The rollback target still serves and its publication could not be attributed to this switch. Restore the pre-switch release to let cancellation lift the database fence."
					sw.RetryAt = w.now().Add(transientBackoffCeiling)
					return sw
				}
				return w.retry(sw, errorCode(err))
			}
		}
		return w.wait(sw)
	}
	if sw.MigrationOperationID != "" && sw.CutoverID != "" && w.MigrationTargets != nil {
		// Only unwind the guest's seal after cancellation won the
		// catalog race against the binding commit.
		if _, err := w.currentLease(ctx, sw); err != nil {
			return sw
		}
		if err := w.MigrationTargets.AbortMigrationTarget(ctx, sw.AccountID, sw.CutoverID, sw.TargetDatabaseID, sw.MigrationOperationID); err != nil &&
			!errors.Is(err, managedpostgres.ErrNotFound) && !errors.Is(err, managedpostgres.ErrUnsupported) {
			return w.retry(sw, "migration_abort_"+errorCode(err))
		}
	}
	if recovery, ok := w.Databases.(reservedRecovery); ok && !sw.KeepsRelease() && sw.TargetDatabaseID != "" {
		if _, err := w.currentLease(ctx, sw); err != nil {
			return sw
		}
		if err := recovery.ReleaseSwitchRecovery(ctx, sw); err != nil {
			return w.retry(sw, errorCode(err))
		}
	}
	if sw.FailureCode == codeCancelled {
		return w.finish(sw, state.DatabaseSwitchCancelled)
	}
	return w.finish(sw, state.DatabaseSwitchFailed)
}

// restoreTarget makes the target live again when an earlier abort attempt
// rolled the release back before it saw the activation commit. Activation
// leaves the fence in place, so no instance served the previous release.
func (w *Worker) restoreTarget(ctx context.Context, sw state.DatabaseSwitch) error {
	if sw.FencedAt == nil || sw.FromDeploymentID == "" || sw.KeepsRelease() {
		return nil
	}
	live, err := w.Releases.LiveDeploymentForScope(ctx, sw.AppID, sw.Scope)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return err
	}
	if live.ID != sw.FromDeploymentID {
		return nil
	}
	if _, err := w.prepareRelease(ctx, sw, sw.TargetDeploymentID, sw.FromDeploymentID); err != nil &&
		!errors.Is(err, state.ErrRollbackTargetAlreadyLive) {
		return err
	}
	return w.promoteRelease(ctx, sw, sw.TargetDeploymentID)
}
