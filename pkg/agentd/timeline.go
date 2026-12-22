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
	// pruneInterval is how often each replica prunes timelines, and
	// pruneBatches how many batches it may delete each time.
	pruneInterval = time.Hour
	pruneBatches  = 20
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
	if err := r.a.store.RecordOutput(ctx, r.claim.AccountID, r.claim.RunID, n); err != nil {
		r.a.log.Warn("agentd: record output", "run_id", r.claim.RunID, "err", err)
	}
}

// pruneTimelines deletes expired timelines once per pruneInterval.
func (a *Agentd) pruneTimelines(ctx context.Context) {
	a.mu.Lock()
	due := time.Since(a.prunedAt) >= pruneInterval
	if due {
		a.prunedAt = time.Now()
	}
	a.mu.Unlock()
	if !due {
		return
	}
	var total int64
	for range pruneBatches {
		n, err := a.store.PruneTimelines(ctx)
		if err != nil {
			if ctx.Err() == nil {
				a.log.Warn("agentd: prune run timelines", "err", err)
			}
			return
		}
		total += n
		if n < api.AgentRunTimelinePruneBatch {
			break
		}
	}
	if total > 0 {
		a.log.Info("agentd: pruned run timelines", "runs", total)
	}
}
