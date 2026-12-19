package agentcontexts

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RunSweepInterval is how often apid removes context runs past their
// plan's retention (ADR-20261218233807 §4).
const RunSweepInterval = 10 * time.Minute

// RunSweeper is the store side of the retention sweep.
type RunSweeper interface {
	SweepRuns(ctx context.Context, now time.Time, batch int) (int64, error)
}

// RunRetentionSweeper sweeps until ctx ends. Each pass removes batches until
// one comes back short; replicas share the work through skip-locked
// deletes.
func RunRetentionSweeper(ctx context.Context, s RunSweeper, log *slog.Logger) {
	ticker := time.NewTicker(RunSweepInterval)
	defer ticker.Stop()
	for {
		SweepRunsOnce(ctx, s, time.Now().UTC(), log)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// SweepRunsOnce runs one retention pass.
func SweepRunsOnce(ctx context.Context, s RunSweeper, now time.Time, log *slog.Logger) {
	for ctx.Err() == nil {
		n, err := s.SweepRuns(ctx, now, api.AgentContextRunSweepBatch)
		if err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("agent contexts: context run retention sweep failed", "err", err)
			}
			return
		}
		if n < api.AgentContextRunSweepBatch {
			return
		}
	}
}
