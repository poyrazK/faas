package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) capturePromotionBatch(ctx context.Context, store state.PromotionReleasePerformanceSnapshotStore, log *slog.Logger, cursor state.ReleasePerformancePromotion, retention time.Duration) state.ReleasePerformancePromotion {
	now := time.Now().UTC()
	readyBefore := now.Add(-api.RequestAnalyticsSettleLag).Truncate(time.Minute).Add(-debugcompare.AutomaticWindow)
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	promotions, err := store.ListDueReleasePerformancePromotions(queryCtx, now.Add(-retention+debugcompare.AutomaticWindow), readyBefore, cursor, automaticReleaseCaptureBatch)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list due release performance promotions", "err", err)
		}
		return cursor
	}
	for _, capture := range promotions {
		if ctx.Err() != nil {
			return cursor
		}
		captureCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.capturePromotion(captureCtx, store, capture)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("capture automatic promotion snapshot", "app", capture.AppID, "promotion", capture.Promotion.ID, "err", err)
		}
		cursor = capture
	}
	if len(promotions) < automaticReleaseCaptureBatch {
		return state.ReleasePerformancePromotion{}
	}
	return cursor
}

func (s *server) capturePromotion(ctx context.Context, store state.PromotionReleasePerformanceSnapshotStore, capture state.ReleasePerformancePromotion) error {
	app, err := s.store.AppByID(ctx, capture.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	days, err := s.releasePerformanceCaptureRetention(ctx, app)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	status, ready := debugcompare.PromotionCaptureTiming(capture.Promotion, now, days)
	if status != api.ReleasePerformanceCapturePending {
		return nil
	}
	summary, evidence, err := debugcompare.BuildPromotionSnapshot(ctx, app.ID, capture.Promotion, now, days,
		func(ctx context.Context, id string, from, until time.Time, route string) (map[string]debugcompare.Stats, error) {
			return s.fetchRouteStats(ctx, app.ID, stringToPgUUID(id), from, until, route, true)
		}, s.releaseSnapshotCoverage(app.ID, now))
	if errors.Is(err, errAutomaticSnapshotCoveragePending) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.SaveAutomaticPromotionSnapshot(ctx, capture, ready.Add(-api.RequestAnalyticsSettleLag), summary, evidence)
}
