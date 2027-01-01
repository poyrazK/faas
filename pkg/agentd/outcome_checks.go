package agentd

import (
	"context"
	"time"
)

const (
	// settleInterval is how often verifying runs are looked at: the most a
	// finished check waits before its run moves on.
	settleInterval = time.Second
	settleBatch    = 100
)

// settleVerified moves runs on once their outcome checks have ended
// (ADR-20261225110748 §2). It runs whether or not this replica starts new
// checks, so turning them off strands no run.
func (a *Agentd) settleVerified(ctx context.Context) {
	tick := time.NewTicker(settleInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := a.SettleVerifiedOnce(ctx); err != nil && ctx.Err() == nil {
				a.log.Warn("agentd: settle verified runs", "err", err)
			}
		}
	}
}

// SettleVerifiedOnce moves the runs whose outcome checks have ended.
func (a *Agentd) SettleVerifiedOnce(ctx context.Context) error {
	moved, err := a.store.SettleVerifyingRuns(ctx, settleBatch, a.deliverer == nil)
	for _, run := range moved {
		a.metrics.finished(run.State)
		a.log.Info("agentd: verified run moved on", "run_id", run.ID, "state", run.State, "outcome", run.OutcomeCode)
	}
	return err
}
