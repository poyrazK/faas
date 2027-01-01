package agentd

// adr: 20270101112000

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// RunSummaryStore writes and deletes summaries of ended runs.
type RunSummaryStore interface {
	SummariseRuns(ctx context.Context) (int64, error)
	PruneRunSummaries(ctx context.Context) (int64, error)
}

// WithRunSummaries has the replica write summaries of ended runs when write
// is set. Expired ones are deleted either way, so that turning the switch off
// keeps none past its retention.
func (a *Agentd) WithRunSummaries(store RunSummaryStore, write bool) *Agentd {
	a.summaries, a.writeSummaries = store, write
	return a
}

func (a *Agentd) summarise(ctx context.Context) {
	for {
		if err := a.SummariseOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: run summaries", "err", err)
		}
		if !sleep(ctx, api.RunSummaryInterval) {
			return
		}
	}
}

// SummariseOnce writes and deletes summaries until none is due or
// pruneBatches ran. Each batch commits on its own.
func (a *Agentd) SummariseOnce(ctx context.Context) error {
	if a.writeSummaries {
		if err := untilNone(ctx, a.summaries.SummariseRuns); err != nil {
			return err
		}
	}
	return untilNone(ctx, a.summaries.PruneRunSummaries)
}

func untilNone(ctx context.Context, batch func(context.Context) (int64, error)) error {
	for range pruneBatches {
		ctx, cancel := context.WithTimeout(ctx, pruneBatchTimeout)
		n, err := batch(ctx)
		cancel()
		if err != nil || n == 0 {
			return err
		}
	}
	return nil
}
