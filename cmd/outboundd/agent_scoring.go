package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/wire"
)

// startAgentScoringWorker grades a sample of finished agent runs
// (ADR-20261222121500 amendment 8), when that is switched on.
func startAgentScoringWorker(ctx context.Context, ops *wire.OpsMetrics, backend *outbound.PostgresBackend, handler *outbound.Handler, log *slog.Logger) error {
	if !agentScoringEnabled() {
		return nil
	}
	runs, err := outbound.NewAgentScoringRuns(ops.Registry())
	if err != nil {
		return fmt.Errorf("outboundd: %w", err)
	}
	// Traces of agents that run elsewhere (ADR-20261228150000 amendment 1)
	// have workers of their own, so neither kind waits for the other.
	for _, store := range []outbound.AgentScoringStore{backend, outbound.PostgresTraceScoring{Backend: backend}} {
		worker := &outbound.AgentScoringWorker{Store: store, Handler: handler, Log: log, Runs: runs}
		go worker.Run(ctx)
	}
	return nil
}
