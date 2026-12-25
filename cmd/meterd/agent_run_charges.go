package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

const (
	agentRunChargeInterval = time.Minute
	agentRunChargeBatch    = 200
)

// agentRunChargeLoop charges platform tenants for finished runs of offered
// agents (ADR-20261222164500 §3). Runs wait in a queue until charged, so a
// pass that fails or a meterd that was down loses nothing.
func agentRunChargeLoop(ctx context.Context, store state.AgentChargeStore, log *slog.Logger) {
	ticker := time.NewTicker(agentRunChargeInterval)
	defer ticker.Stop()
	for {
		chargeAgentRuns(ctx, store, log)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// chargeAgentRuns charges until no full batch is left.
func chargeAgentRuns(ctx context.Context, store state.AgentChargeStore, log *slog.Logger) {
	total := 0
	for ctx.Err() == nil {
		n, err := store.ChargeFinishedAgentRuns(ctx, agentRunChargeBatch)
		if err != nil {
			if ctx.Err() == nil {
				log.Warn("meterd: charge agent runs", "err", err)
			}
			break
		}
		total += n
		if n < agentRunChargeBatch {
			break
		}
	}
	if total > 0 {
		log.Info("meterd: charged agent runs", "runs", total)
	}
}
