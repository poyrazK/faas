package sched

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// A notification is only a wakeup hint: another schedd can acknowledge the
// shared snapshot_prime outbox row before the owning schedd completes Prime.
// Recheck old snapshot_prepare rows so a missed or prematurely acknowledged
// hint cannot leave a deployment pending indefinitely. A grace period avoids
// racing ordinary primes; the instance and work-pool checks protect longer
// captures and retries.
const (
	primeRecoveryInterval = time.Minute
	primeRecoveryDelay    = 2 * time.Minute
	primeRecoveryPageSize = 64
	primeRecoveryMaxPages = 4
)

func (l *Loop) dispatchPrimeRecovery(ctx context.Context) {
	l.submitWork(workPrimeRecovery, "fleet", func() { l.runPrimeRecovery(ctx) })
}

func (l *Loop) runPrimeRecovery(ctx context.Context) {
	cutoff := l.now().UTC().Add(-primeRecoveryDelay)
	for page := 0; page < primeRecoveryMaxPages && ctx.Err() == nil; page++ {
		deps, err := l.engine.store.ListDeploymentsForOperator(ctx, state.OperatorDeploymentFilter{
			Statuses:      []state.DeploymentStatus{state.DeploySnapshotting},
			CreatedBefore: cutoff,
			OldestFirst:   true,
			Limit:         primeRecoveryPageSize,
			Offset:        l.primeRecoveryOffset,
		})
		l.primeMetrics.observeQuery(ctx, err)
		if err != nil {
			l.log.Warn("sched: list snapshot prime recovery candidates", "err", err)
			return
		}
		// Keep progress across ticks even when every candidate is held or
		// belongs to another node. Wrap at the end to revisit older rows whose
		// eligibility changed, including rows shifted by concurrent removals.
		if len(deps) < primeRecoveryPageSize {
			l.primeRecoveryOffset = 0
		} else {
			l.primeRecoveryOffset += len(deps)
		}
		for _, dep := range deps {
			if ctx.Err() != nil {
				return
			}
			if err := l.recoverPrimeCandidate(ctx, dep.ID, cutoff); err != nil {
				l.log.Warn("sched: inspect snapshot prime recovery candidate", "deployment", dep.ID, "err", err)
			}
		}
		if len(deps) < primeRecoveryPageSize {
			return
		}
	}
}

func (l *Loop) recoverPrimeCandidate(ctx context.Context, deploymentID string, cutoff time.Time) (err error) {
	outcome := "ineligible"
	defer func() { l.primeMetrics.observeCandidate(ctx, outcome, err) }()
	// The fleet listing is a candidate index, not the decision: re-read the
	// full row because rollback cancellation or a normal prime may have won.
	dep, err := l.engine.store.DeploymentByID(ctx, deploymentID)
	if errors.Is(err, state.ErrNotFound) {
		outcome = "not_found"
		return nil
	}
	if err != nil {
		return err
	}
	if dep.EnvironmentWorkloadHeld() || dep.Status != state.DeploySnapshotting || len(dep.StageState) == 0 {
		return nil
	}
	if allowed, err := l.engine.releaseAllowsPrime(ctx, dep); err != nil || !allowed {
		outcome = "release_blocked"
		return err
	}
	var stage state.StageState
	if err := json.Unmarshal(dep.StageState, &stage); err != nil {
		return err
	}
	if stage.HostingVerificationPending() {
		// A candidate under hosting verification is not a lost handoff
		// (ADR-20261219120000): a no-snapshot activation retries its smoke
		// for minutes with the deployment still snapshotting.
		outcome = "hosting_verification"
		return nil
	}
	if stage.Current != state.StageSnapshotPrepare || stage.CurrentStartedAt == nil || !stage.CurrentStartedAt.Before(cutoff) {
		if stage.Current == state.StageSnapshotPrepare && stage.CurrentStartedAt != nil {
			outcome = "grace"
		}
		return nil
	}
	if agents, ok := l.engine.store.(state.AgentWaitStore); ok {
		// imaged has the candidate and holds it for its agents' images and
		// test cases (ADR-20261223120000 §5, §6), so its handoff is not lost
		// either.
		waits, err := agents.DeploymentWaitsForAgents(ctx, dep.ID)
		if err != nil {
			return err
		}
		if waits {
			outcome = "agent_wait"
			return nil
		}
	}
	app, err := l.engine.store.AppByID(ctx, dep.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if dep.RootfsKey == "" && app.Type != state.AppTypeAgents {
		return nil // nothing to boot yet
	}
	if app.Status == state.AppDeleted || !l.engine.ownsAppDecision(app) {
		if app.Status != state.AppDeleted {
			outcome = "not_owned"
		}
		return nil
	}
	if snap, err := l.engine.store.LatestSnapshot(ctx, dep.ID); err == nil {
		// Rollback requeues an old deployment. Its earlier snapshot may
		// still exist, but only a capture after this snapshot_prepare
		// attempt proves the new handoff completed.
		if snap.CreatedAt.After(*stage.CurrentStartedAt) {
			outcome = "snapshot_recorded"
			return nil
		}
	} else if !errors.Is(err, state.ErrNotFound) {
		return err
	}
	instances, err := l.engine.store.ListLatestInstancesForApp(ctx, app.ID, 64)
	if err != nil {
		return err
	}
	changedAt, changed, err := state.RuntimeConfigChangedAtForScope(ctx, l.engine.store, app.ID, dep.Scope)
	if err != nil {
		return err
	}
	if !changed {
		changedAt = time.Unix(0, 0).UTC()
	}
	for _, ins := range instances {
		if ins.DeploymentID == dep.ID && ins.StartedAt.After(*stage.CurrentStartedAt) &&
			ins.Mode == string(state.InstanceModeWorker) && (ins.State == string(state.StateRunning) || ins.State == string(state.StateDraining)) {
			retired, retireErr := l.engine.retireStalePrimeWorker(ctx, app, dep, ins)
			if retireErr != nil {
				return retireErr
			}
			if retired {
				continue
			}
		}
		// A PARKED instance means capture finished and imaged may still be
		// handling snapshot_written. A guest older than the config stamp
		// cannot publish, so it must not suppress recovery indefinitely.
		// Older parked instances from before a rollback requeue also do not
		// protect the new attempt.
		if ins.DeploymentID == dep.ID && ins.StartedAt.After(*stage.CurrentStartedAt) &&
			(state.State(ins.State).CountsForRAM() ||
				(state.State(ins.State) == state.StateParked && !l.engine.runtimeConfigReceiptStale(ctx, ins, changedAt, dep.Scope))) {
			outcome = "active"
			if state.State(ins.State) == state.StateParked {
				outcome = "publication_pending"
			}
			if ins.State == string(state.StateParked) || ins.State == string(state.StateRunning) {
				// Prime resumes capture, a retained activation message, or worker
				// readiness under its allocation lock without starting another VM.
				l.dispatchPrime(ctx, app.ID, dep.ID)
			}
			return nil
		}
	}
	l.log.Warn("sched: recovering lost snapshot prime handoff", "app", app.ID, "deployment", dep.ID)
	outcome = "dispatch_requested"
	l.dispatchPrime(ctx, app.ID, dep.ID)
	return nil
}
