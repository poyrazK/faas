package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/outbound"
)

// startAgentContextEmbeddingWorkers runs the workers of search by meaning
// (ADR-20261218233807 amendment 13), woken by agent_context_embedding and
// polling as a fallback.
func startAgentContextEmbeddingWorkers(ctx context.Context, pool *pgxpool.Pool, store outbound.AgentContextEmbeddingStore, handler *outbound.Handler, log *slog.Logger) {
	workers := map[string]int{
		outbound.AgentContextEmbedFile:  api.AgentContextEmbedFileWorkers,
		outbound.AgentContextEmbedQuery: api.AgentContextEmbedQueryWorkers,
	}
	wake := map[string]chan struct{}{}
	for kind, n := range workers {
		wake[kind] = make(chan struct{}, n)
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
	for kind, n := range workers {
		busy := &outbound.EmbeddingAccounts{}
		for range n {
			w := &outbound.AgentContextEmbeddingWorker{Store: store, Handler: handler, Kind: kind, Busy: busy, Wake: wake[kind], Log: log}
			go w.Run(ctx)
		}
	}
}
