package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/wire"
)

// startAgentMemoryWorker reads finished agent runs for facts their agent
// should remember (ADR-20261224201500), when that is switched on.
func startAgentMemoryWorker(ctx context.Context, ops *wire.OpsMetrics, backend *outbound.PostgresBackend, handler *outbound.Handler, log *slog.Logger) error {
	if !agentMemoryEnabled() {
		return nil
	}
	runs, err := outbound.NewAgentMemoryRuns(ops.Registry())
	if err != nil {
		return fmt.Errorf("outboundd: %w", err)
	}
	worker := &outbound.AgentMemoryWorker{Store: backend, Handler: handler, Log: log, Runs: runs}
	go worker.Run(ctx)
	return nil
}
