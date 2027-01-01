package fcvm

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Loading the host ruleset replaces all of it and takes 30-40 ms. Each
// sandbox start loaded it for itself, one start at a time, so 20 starts
// together waited up to 1.2 s for the last one's rules (production-us,
// 2026-12-30). Updates that arrive while a load runs now share the next one.

// hostRenderTimeout bounds one try of a shared load, which outlives any one caller.
const hostRenderTimeout = 30 * time.Second

type hostRenderBatch struct {
	force bool
	// callers is final once the batch has left hostRenderBatches.next.
	callers int
	load    func(ctx context.Context, force bool) error
	done    chan struct{}
	err     error
}

// hostRenderBatches runs one load at a time and gathers the callers that
// arrive meanwhile into the next.
type hostRenderBatches struct {
	mu      sync.Mutex
	running bool
	next    *hostRenderBatch
}

// run returns once a load that began after this call has ended, with its
// result: load reads the manager's state when it begins, so what the caller
// recorded before the call is in the ruleset. A caller whose ctx ends stops
// waiting; the load goes on for the others.
func (b *hostRenderBatches) run(ctx context.Context, force bool, load func(ctx context.Context, force bool) error) error {
	b.mu.Lock()
	batch := b.next
	if batch == nil {
		batch = &hostRenderBatch{load: load, done: make(chan struct{})}
		b.next = batch
	}
	batch.force = batch.force || force
	batch.callers++
	if !b.running {
		b.running = true
		// The loads outlive this caller: others may wait for them.
		go b.drain(context.WithoutCancel(ctx))
	}
	b.mu.Unlock()
	select {
	case <-batch.done:
		return batch.err
	case <-ctx.Done():
		return fmt.Errorf("fcvm: wait for the host ruleset: %w", ctx.Err())
	}
}

func (b *hostRenderBatches) drain(ctx context.Context) {
	for {
		b.mu.Lock()
		batch := b.next
		b.next = nil
		if batch == nil {
			b.running = false
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		batch.run(ctx)
	}
}

// run loads the ruleset for every caller of the batch. A failure would reach
// all of them, where each used to load for itself and only one failed, so a
// shared load is tried a second time.
func (b *hostRenderBatch) run(ctx context.Context) {
	defer close(b.done)
	b.err = b.loadOnce(ctx)
	if b.err != nil && b.callers > 1 {
		slog.Default().Warn("fcvm: shared host ruleset load failed; trying again", "updates", b.callers, "err", b.err)
		b.err = b.loadOnce(ctx)
	}
}

func (b *hostRenderBatch) loadOnce(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, hostRenderTimeout)
	defer cancel()
	return b.load(ctx, b.force)
}
