package agentd

import (
	"bytes"
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontent"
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

// outputTextMax is how much output text waits for the next note: one part,
// and what is dropped where the text was cut.
const outputTextMax = api.AgentRunContentPartMaxBytes + agentcontent.CutSlackBytes

// outputNote is the output a run wrote since its last timeline event. text
// is only kept for a version that records content.
type outputNote struct {
	bytes   int64
	notedAt time.Time
	text    []byte
	cut     bool
}

// noteOutput counts one more chunk and records the output at most every
// api.AgentRunOutputEventSec, starting with the run's first.
func (r *run) noteOutput(ctx context.Context, chunk []byte) {
	r.output.bytes += int64(len(chunk))
	if r.claim.RecordContent {
		r.output.text = append(r.output.text, chunk...)
		if over := len(r.output.text) - outputTextMax; over > 0 {
			r.output.text = append(r.output.text[:0], r.output.text[over:]...)
			r.output.cut = true
		}
	}
	if time.Since(r.output.notedAt) >= api.AgentRunOutputEventSec*time.Second {
		r.flushOutput(ctx, false)
	}
}

// flushOutput records the output not recorded yet. Unless last, a line still
// being written waits for the next note, so a secret on it is seen whole: all
// of it, or its last word when it is long. A last word too long to wait, such as
// file data, is counted and not recorded. A failed write only costs the
// timeline that event.
func (r *run) flushOutput(ctx context.Context, last bool) {
	var held []byte
	text, cutNext := r.output.text, false
	if !last {
		end := bytes.LastIndexByte(text, '\n') + 1
		if len(text)-end >= outputTextMax/2 {
			end = bytes.LastIndexAny(text, agentcontent.WordEnds) + 1
		}
		if cutNext = len(text)-end >= outputTextMax/2; !cutNext {
			held = bytes.Clone(text[end:])
		}
		text = text[:end]
	}
	n := r.output.bytes - int64(len(held))
	if n <= 0 {
		return
	}
	var part agentcontent.Part
	if len(text) > 0 {
		part = agentcontent.Tail(string(text), r.output.cut)
		part.Truncated = part.Truncated || cutNext
	}
	r.output = outputNote{bytes: int64(len(held)), text: held, cut: cutNext, notedAt: time.Now()}
	ctx, cancel := context.WithTimeout(ctx, outputNoteTimeout)
	defer cancel()
	if err := r.a.store.RecordOutput(ctx, r.claim.AccountID, r.claim.RunID, r.claim.LeaseToken, n, part); err != nil {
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
		if err := a.PruneConversationsOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: prune conversations", "err", err)
		}
		if err := a.PruneWorkspacesOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: prune run workspaces", "err", err)
		}
		if err := a.PruneCheckpointsOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: prune run checkpoints", "err", err)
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
