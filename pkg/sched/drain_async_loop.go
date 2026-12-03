package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
)

// asyncLoopRetryAfter only has to be positive: FailInvocation dead-letters a
// claimed row whose attempts reach the budget instead of rescheduling it.
const asyncLoopRetryAfter = time.Second

// deadLetterAsyncLoop settles a claimed invocation whose async hop count is
// past api.AsyncHopLimit without delivering it (ADR-20261201020000): no wake,
// no attempt against the app, and a last error that names the loop. It
// reports whether it took the invocation.
func (d *Drain) deadLetterAsyncLoop(ctx context.Context, inv state.Invocation) bool {
	hop := api.AsyncHopFromHeaders(inv.Headers)
	if hop <= api.AsyncHopLimit {
		return false
	}
	message := fmt.Sprintf("%s: this delivery is %d async enqueues deep, past the limit of %d; a handler is probably re-enqueueing its own work (queue send, event publish, invoke/async or a function send())",
		api.AsyncLoopDetectedError, hop, api.AsyncHopLimit)
	budget := max(inv.Attempts, 1)
	if err := d.store.FailInvocation(ctx, inv.ID, message, asyncLoopRetryAfter, budget, state.WithInvocationClaim(inv)); err != nil {
		d.log.Warn("drain: dead-letter async loop", "inv", logsanitize.Field(inv.ID), "hop", hop, "err", err)
		return true
	}
	d.log.Info("drain: async loop dead-lettered", "inv", logsanitize.Field(inv.ID), "app_id", inv.AppID, "hop", hop)
	d.emitDeadLetter(ctx, inv, api.AsyncLoopDetectedError)
	return true
}
