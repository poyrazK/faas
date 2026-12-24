package meter

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// DocsFeedbackRetentionOnce deletes docs reports older than
// api.DocsFeedbackRetention (ADR-20261223190000), in RetentionBatchSize
// batches up to MaxRetentionBatches.
func DocsFeedbackRetentionOnce(ctx context.Context, store state.DocsFeedbackStore, now time.Time) (int64, error) {
	cutoff := now.Add(-api.DocsFeedbackRetention)
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		n, err := store.DeleteDocsFeedbackBefore(ctx, cutoff, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("docs feedback retention (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += n
		if n < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// DocsFeedbackRetentionLoop runs DocsFeedbackRetentionOnce every interval
// until ctx is done. A batch-cap hit resumes on the next tick.
func DocsFeedbackRetentionLoop(ctx context.Context, store state.DocsFeedbackStore, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		interval = DefaultRetentionInterval
	}
	if log == nil {
		log = slog.Default()
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if n, err := DocsFeedbackRetentionOnce(ctx, store, now); err != nil {
				log.Warn("docs feedback retention tick", "rows_deleted", n, "err", err)
			} else if n > 0 {
				log.Info("docs feedback retention tick ok", "rows_deleted", n)
			}
		}
	}
}
