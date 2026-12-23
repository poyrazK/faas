package main

// adr: 20261222164500 — a pass charges full batches until the queue is
// short, and stops at an error until the next pass.

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

type chargeBatches struct {
	state.AgentChargeStore
	sizes []int
	calls int
}

func (c *chargeBatches) ChargeFinishedAgentRuns(_ context.Context, limit int) (int, error) {
	if c.calls++; c.calls > len(c.sizes) {
		return 0, errors.New("database is down")
	}
	return min(c.sizes[c.calls-1], limit), nil
}

func TestChargeAgentRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		sizes []int
		calls int
	}{
		"empty queue":    {[]int{0, 9}, 1},
		"full batches":   {[]int{agentRunChargeBatch, agentRunChargeBatch, 3, 9}, 3},
		"stops on error": {[]int{agentRunChargeBatch}, 2},
	} {
		store := &chargeBatches{sizes: tc.sizes}
		chargeAgentRuns(t.Context(), store, slog.New(slog.DiscardHandler))
		if store.calls != tc.calls {
			t.Errorf("%s: %d passes, want %d", name, store.calls, tc.calls)
		}
	}
}
