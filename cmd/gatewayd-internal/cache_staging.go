package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func watchCacheStages(ctx context.Context, store *state.PgStore, cache *gateway.ResponseCache, session *trafficRuntimeSession, log *slog.Logger) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			cache.SweepCacheStages()
			epoch, lost := session.current()
			if lost || epoch.Generation == 0 {
				continue
			}
			read, cancel := context.WithTimeout(ctx, time.Second)
			stages, err := store.ListPendingCacheStages(read, epoch)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("gateway: read pending cache stages", "err", err)
				}
				continue
			}
			for _, stage := range stages {
				if err := cache.StageCachePublication(stage); err != nil {
					// A failure leaves the group unacknowledged so the
					// promotion can wait or offer the normal refresh.
					continue
				}
				write, cancel := context.WithTimeout(ctx, time.Second)
				err := store.AcknowledgeCacheStage(write, epoch, stage)
				cancel()
				if err != nil && ctx.Err() == nil {
					log.Warn("gateway: acknowledge cache stage", "err", err)
				}
			}
		}
	}
}
