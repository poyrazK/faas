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

// NeedSweeper is the optional store side of the needs retention sweep
// (ADR-20261218233807 §6).
type NeedSweeper interface {
	SweepNeeds(ctx context.Context, now time.Time, batch int) (int64, error)
}

// SweepRunsOnce runs one retention pass over runs, then needs and
// finished evaluations.
func SweepRunsOnce(ctx context.Context, s RunSweeper, now time.Time, log *slog.Logger) {
	sweepBatches(ctx, "context run", func() (int64, error) { return s.SweepRuns(ctx, now, api.AgentContextRunSweepBatch) }, log)
	if needs, ok := s.(NeedSweeper); ok {
		sweepBatches(ctx, "context need", func() (int64, error) { return needs.SweepNeeds(ctx, now, api.AgentContextRunSweepBatch) }, log)
	}
	if evals, ok := s.(EvaluationSweeper); ok {
		sweepBatches(ctx, "context evaluation", func() (int64, error) {
			return evals.SweepEvaluations(ctx, now, api.AgentContextRunSweepBatch)
		}, log)
	}
	if suites, ok := s.(SuiteSweeper); ok {
		sweepBatches(ctx, "context suite", func() (int64, error) {
			return suites.SweepSuites(ctx, now, api.AgentContextRunSweepBatch)
		}, log)
	}
	if syncs, ok := s.(GitSyncSweeper); ok {
		sweepBatches(ctx, "context git sync", func() (int64, error) {
			return syncs.SweepGitSyncs(ctx, now, api.AgentContextRunSweepBatch)
		}, log)
	}
	if checks, ok := s.(CheckSweeper); ok {
		sweepBatches(ctx, "context check", func() (int64, error) {
			return checks.SweepChecks(ctx, now, api.AgentContextRunSweepBatch)
		}, log)
	}
	if vectors, ok := s.(EmbeddingSweeper); ok {
		sweepBatches(ctx, "context embedding", func() (int64, error) {
			return vectors.SweepEmbeddings(ctx, now, api.AgentContextRunSweepBatch)
		}, log)
	}
}

// CheckSweeper is the optional store side of the pull request check
// retention sweep (amendment 11).
type CheckSweeper interface {
	SweepChecks(ctx context.Context, now time.Time, batch int) (int64, error)
}

// EmbeddingSweeper is the optional store side of removing unused vectors
// (amendment 13).
type EmbeddingSweeper interface {
	SweepEmbeddings(ctx context.Context, now time.Time, batch int) (int64, error)
}

// GitSyncSweeper is the optional store side of the git sync retention
// sweep (amendment 10).
type GitSyncSweeper interface {
	SweepGitSyncs(ctx context.Context, now time.Time, batch int) (int64, error)
}

func sweepBatches(ctx context.Context, what string, batch func() (int64, error), log *slog.Logger) {
	for ctx.Err() == nil {
		n, err := batch()
		if err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("agent contexts: "+what+" retention sweep failed", "err", err)
			}
			return
		}
		if n < api.AgentContextRunSweepBatch {
			return
		}
	}
}

// DraftInterval is how often apid applies drafted diffs (ADR-20261218233807
// §8).
const DraftInterval = 3 * time.Second

// DraftMaterializer is the store side of applying drafted diffs.
type DraftMaterializer interface {
	MaterializeDrafts(ctx context.Context, limit int) (int, error)
	// MaterializeSuggestions proposes suggested fixes and starts their tests
	// (amendment 15).
	MaterializeSuggestions(ctx context.Context, limit int) (int, error)
}

// RunDraftMaterializer applies drafted diffs until ctx ends.
func RunDraftMaterializer(ctx context.Context, s DraftMaterializer, log *slog.Logger) {
	ticker := time.NewTicker(DraftInterval)
	defer ticker.Stop()
	for {
		if _, err := s.MaterializeDrafts(ctx, 10); err != nil && ctx.Err() == nil && log != nil {
			log.Warn("agent contexts: apply drafted proposals failed", "err", err)
		}
		if _, err := s.MaterializeSuggestions(ctx, 10); err != nil && ctx.Err() == nil && log != nil {
			log.Warn("agent contexts: propose suggested fixes failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
