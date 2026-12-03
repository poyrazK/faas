package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseEventExecutionWatch(ctx context.Context, deploymentID string) *api.ReleaseEventExecutionWatch {
	store, ok := s.store.(state.ReleaseEventExecutionWatchStore)
	if !ok {
		return nil
	}
	report, err := store.ReadReleaseEventExecutionWatch(ctx, deploymentID)
	if err != nil {
		s.log.Warn("read release event execution watch", "deployment", deploymentID, "err", err)
	}
	return report
}

func (s *server) sweepReleaseEventExecutionWatches(ctx context.Context) {
	store, ok := s.store.(state.ReleaseEventExecutionWatchStore)
	if !ok {
		return
	}
	ids, err := store.DueReleaseEventExecutionWatches(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("list release event execution watches", "err", err)
		}
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := store.SampleReleaseEventExecutionWatch(bounded, id)
		cancel()
		if err != nil {
			s.log.Warn("sample release event execution watch", "window", id, "err", err)
		}
	}
}
