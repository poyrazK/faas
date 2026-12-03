package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseEventLossWatch(ctx context.Context, deploymentID string) *api.ReleaseEventLossWatch {
	store, ok := s.store.(state.ReleaseEventLossWatchStore)
	if !ok {
		return nil
	}
	report, err := store.ReadReleaseEventLossWatch(ctx, deploymentID)
	if err != nil {
		s.log.Warn("read release event loss watch", "deployment", deploymentID, "err", err)
	}
	return report
}

func (s *server) runReleaseEventLossWatchWorker(ctx context.Context) {
	store, ok := s.store.(state.ReleaseEventLossWatchStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(api.PostReleaseWatchCheckIntervalSeconds * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		s.sweepReleaseEventLossWatches(bounded, store)
		cancel()
		bounded, cancel = context.WithTimeout(ctx, 30*time.Second)
		s.sweepReleaseEventExecutionWatches(bounded)
		cancel()
		bounded, cancel = context.WithTimeout(ctx, 30*time.Second)
		s.sweepReleaseEventWatchRollbacks(bounded)
		cancel()
		bounded, cancel = context.WithTimeout(ctx, 30*time.Second)
		s.sweepReleaseEventHandlerChecks(bounded)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) sweepReleaseEventLossWatches(ctx context.Context, store state.ReleaseEventLossWatchStore) {
	ids, err := store.DueReleaseEventLossWatches(ctx, api.PostReleaseWatchBatchSize)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("list release event loss watches", "err", err)
		}
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
		report, err := store.SampleReleaseEventLossWatch(bounded, id)
		cancel()
		if err != nil {
			s.log.Warn("sample release event loss watch", "window", id, "err", err)
		} else if report != nil && report.AlertedAt != nil && report.ObservedAt.Equal(*report.AlertedAt) {
			s.log.Warn("release event loss exceeded", "deployment", report.DeploymentID, "lost", report.LostEventCount, "budget", report.MaxEventLoss)
		}
	}
}
