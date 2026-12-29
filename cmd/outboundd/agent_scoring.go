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
	worker := &outbound.AgentScoringWorker{Store: backend, Handler: handler, Log: log, Runs: runs}
	go worker.Run(ctx)
	return nil
}
