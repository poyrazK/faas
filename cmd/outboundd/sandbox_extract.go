package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/outbound"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxExtractEnabled is the worker's switch (ADR-20261210083758 §7):
// extractions wait for an answer, and time out, until it is on.
func sandboxExtractEnabled(getenv func(string) string) bool {
	return getenv("FAAS_OUTBOUNDD_SANDBOX_EXTRACT") == "1"
}

// sandboxExtractStore adapts the agents store's sandbox_extractions to the
// worker.
type sandboxExtractStore struct{ store *agentstore.Store }

func (s sandboxExtractStore) ClaimSandboxExtraction(ctx context.Context) (outbound.SandboxExtractJob, bool, error) {
	e, ok, err := s.store.ClaimSandboxExtraction(ctx)
	if err != nil || !ok {
		return outbound.SandboxExtractJob{}, ok, err
	}
	return outbound.SandboxExtractJob{ActionID: e.ActionID, AccountID: e.AccountID, IntegrationID: e.IntegrationID, Model: e.Model,
		Schema: e.Schema, Instruction: e.Instruction, Page: e.Page, CreatedAt: e.CreatedAt}, true, nil
}

func (s sandboxExtractStore) CompleteSandboxExtraction(ctx context.Context, actionID string, r outbound.SandboxExtractResult) error {
	return s.store.CompleteSandboxExtraction(ctx, actionID, agentstore.SandboxExtractionOutcome{Data: r.Data, ErrorCode: r.ErrorCode,
		ErrorDetail: r.ErrorDetail, AIRequestID: r.AIRequestID, Usage: r.Usage})
}

// startSandboxExtractWorker runs the extraction worker, woken by
// sandbox_extraction_created and polling as a fallback.
func startSandboxExtractWorker(ctx context.Context, pool *pgxpool.Pool, handler *outbound.Handler, log *slog.Logger) {
	wake := make(chan struct{}, 1)
	if notes, err := db.SubscribeWithReconnect(ctx, pool, []string{db.NotifySandboxExtractionCreated}, log); err != nil {
		log.Warn("outboundd: sandbox extractions are picked up by polling only", "err", err)
	} else {
		go func() {
			for range notes {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}()
	}
	worker := &outbound.SandboxExtractWorker{Store: sandboxExtractStore{store: agentstore.New(pool)}, Handler: handler, Wake: wake, Log: log}
	go worker.Run(ctx)
}
