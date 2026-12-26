package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/outbound"
)

// agentContextQueryWorkers is how many searches' queries are embedded at
// once. One worker indexes files.
const agentContextQueryWorkers = 4

// startAgentContextEmbeddingWorkers runs the workers of search by meaning
// (ADR-20261218233807 amendment 13), woken by agent_context_embedding and
// polling as a fallback.
func startAgentContextEmbeddingWorkers(ctx context.Context, pool *pgxpool.Pool, store outbound.AgentContextEmbeddingStore, handler *outbound.Handler, log *slog.Logger) {
	wake := map[string]chan struct{}{
		outbound.AgentContextEmbedFile:  make(chan struct{}, 1),
		outbound.AgentContextEmbedQuery: make(chan struct{}, agentContextQueryWorkers),
	}
	if notes, err := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifyAgentContextEmbedding}, log); err != nil {
		log.Warn("outboundd: agent context embeddings are picked up by polling only", "err", err)
	} else {
		go func() {
			for n := range notes {
				select {
				case wake[n.Payload] <- struct{}{}:
				default:
				}
			}
		}()
	}
	run := func(kind string) {
		w := &outbound.AgentContextEmbeddingWorker{Store: store, Handler: handler, Kind: kind, Wake: wake[kind], Log: log}
		go w.Run(ctx)
	}
	run(outbound.AgentContextEmbedFile)
	for range agentContextQueryWorkers {
		run(outbound.AgentContextEmbedQuery)
	}
}
