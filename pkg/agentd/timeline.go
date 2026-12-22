package agentd

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Run timelines (ADR-20261222121500). The database records every state
// change itself; agentd adds how much output a run writes, and removes the
// timelines of runs past their plan's retention.

const (
	// outputNoteTimeout bounds one output note: the run's stream waits on it.
	outputNoteTimeout = 2 * time.Second
	// pruneInterval is how often each replica prunes timelines, pruneBatches
	// how many batches it may delete each time, and pruneBatchTimeout how
	// long one may take.
	pruneInterval     = time.Hour
	pruneBatches      = 200
	pruneBatchTimeout = 30 * time.Second
)

// outputNote counts the output a run wrote since its last timeline event.
type outputNote struct {
	bytes   int64
	notedAt time.Time
}

// noteOutput counts n more bytes and records them at most every
// api.AgentRunOutputEventSec, starting with the run's first output.
func (r *run) noteOutput(ctx context.Context, n int) {
	r.output.bytes += int64(n)
	if time.Since(r.output.notedAt) >= api.AgentRunOutputEventSec*time.Second {
		r.flushOutput(ctx)
	}
}

// flushOutput records the bytes not recorded yet. A failed write only costs
// the timeline that event.
func (r *run) flushOutput(ctx context.Context) {
	if r.output.bytes == 0 {
		return
	}
	n := r.output.bytes
	r.output = outputNote{notedAt: time.Now()}
	ctx, cancel := context.WithTimeout(ctx, outputNoteTimeout)
	defer cancel()
	if err := r.a.store.RecordOutput(ctx, r.claim.AccountID, r.claim.RunID, r.claim.LeaseToken, n); err != nil {
		r.a.log.Warn("agentd: record output", "run_id", r.claim.RunID, "err", err)
	}
}

// prune deletes expired timelines at start and then every pruneInterval, away
// from the lease sweep: a large backlog must not hold up expired leases.
func (a *Agentd) prune(ctx context.Context) {
	for {
		if err := a.PruneOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: prune run timelines", "err", err)
		}
		if !sleep(ctx, pruneInterval) {
			return
		}
	}
}

// PruneOnce deletes expired timelines until none is left, another replica is
// pruning, or pruneBatches ran. Each batch commits on its own, so a failure
// keeps what the earlier ones deleted.
func (a *Agentd) PruneOnce(ctx context.Context) error {
	var total int64
	defer func() {
		if total > 0 {
			a.log.Info("agentd: pruned run timelines", "rows", total)
		}
	}()
	for range pruneBatches {
		n, err := a.pruneBatch(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		total += n
	}
	return nil
}

func (a *Agentd) pruneBatch(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, pruneBatchTimeout)
	defer cancel()
	return a.store.PruneTimelines(ctx)
}
