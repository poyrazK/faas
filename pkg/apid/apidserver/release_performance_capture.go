package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
	"github.com/onebox-faas/faas/pkg/state"
)

const automaticReleaseCaptureBatch = 16

var errAutomaticSnapshotCoveragePending = errors.New("automatic performance snapshot telemetry coverage is pending")

func startAutomaticReleasePerformanceSnapshots(ctx context.Context, s *server, log *slog.Logger, getenv func(string) string) {
	store, ok := s.store.(state.AutomaticReleasePerformanceSnapshotStore)
	if !ok {
		return
	}
	s.releasePerformanceCaptureEnabled = func() bool { return getenv("FAAS_REQUEST_TELEMETRY_ENABLED") != "false" }
	rolloutStore, _ := s.store.(state.RolloutReleasePerformanceSnapshotStore)
	promotionStore, _ := s.store.(state.PromotionReleasePerformanceSnapshotStore)
	maxRetention := 0
	for _, plan := range api.Plans {
		limits := api.MustLimitsFor(plan)
		if limits.DebugTelemetryEnabled {
			maxRetention = max(maxRetention, limits.DebugTelemetryRetentionDays)
		}
	}
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var cursor state.ReleasePerformanceHandoff
		var rolloutCursor state.ReleasePerformanceRolloutStage
		var promotionCursor state.ReleasePerformancePromotion
		var seedCursor string
		seedFinished := false
		retention := time.Duration(maxRetention) * 24 * time.Hour
		for ctx.Err() == nil {
			if s.releasePerformanceCaptureEnabled() {
				cursor = s.captureReleasePerformanceBatch(ctx, store, log, cursor, retention)
				if rolloutStore != nil && ctx.Err() == nil {
					rolloutCursor = s.captureRolloutStageBatch(ctx, rolloutStore, log, rolloutCursor, retention)
				}
				if promotionStore != nil && ctx.Err() == nil {
					if !seedFinished {
						seedCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
						next, err := promotionStore.SeedReleaseFullTraffic(seedCtx, seedCursor, 64)
						cancel()
						seedCursor, seedFinished = next, next == "" && err == nil
						if err != nil && ctx.Err() == nil {
							log.Warn("observe existing full traffic releases", "err", err)
						}
					}
					promotionCursor = s.capturePromotionBatch(ctx, promotionStore, log, promotionCursor, retention)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *server) captureReleasePerformanceBatch(ctx context.Context, store state.AutomaticReleasePerformanceSnapshotStore, log *slog.Logger, cursor state.ReleasePerformanceHandoff, retention time.Duration) state.ReleasePerformanceHandoff {
	now := time.Now().UTC()
	// This upper bound includes only handoffs whose last complete target
	// minute has settled. Receipt timestamps may fall between minutes.
	readyBefore := now.Add(-api.RequestAnalyticsSettleLag).Truncate(time.Minute).Add(-debugcompare.AutomaticWindow)
	since := now.Add(-retention + debugcompare.AutomaticWindow)
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	handoffs, err := store.ListDueReleasePerformanceHandoffs(queryCtx, since, readyBefore, cursor, automaticReleaseCaptureBatch)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list due release performance handoffs", "err", err)
		}
		return cursor
	}
	for _, handoff := range handoffs {
		if ctx.Err() != nil {
			return cursor
		}
		captureCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.captureReleasePerformance(captureCtx, store, handoff)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("capture automatic release performance snapshot", "app", handoff.AppID, "deployment", handoff.TargetID, "err", err)
		}
		cursor = handoff
	}
	if len(handoffs) < automaticReleaseCaptureBatch {
		// Restart the scan to retry deferred receipts and pick up releases
		// that became eligible under a changed plan or capability gate.
		return state.ReleasePerformanceHandoff{}
	}
	return cursor
}

func (s *server) captureReleasePerformance(ctx context.Context, store state.AutomaticReleasePerformanceSnapshotStore, handoff state.ReleasePerformanceHandoff) error {
	baseline, err := uuid.Parse(handoff.BaselineID)
	if err != nil || baseline == uuid.Nil || baseline.String() == handoff.TargetID {
		return errors.New("invalid baseline in full traffic handoff")
	}
	app, err := s.store.AppByID(ctx, handoff.AppID)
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
	if debugcompare.AutomaticCaptureTiming(handoff.RecordedAt, now, days).Status != api.ReleasePerformanceCapturePending {
		return nil
	}
	summary, evidence, err := debugcompare.BuildAutomaticSnapshot(ctx, app.ID, baseline.String(), handoff.TargetID,
		handoff.RecordedAt, now, days, func(ctx context.Context, id string, from, until time.Time, route string) (map[string]debugcompare.Stats, error) {
			return s.fetchRouteStats(ctx, app.ID, stringToPgUUID(id), from, until, route, false)
		}, s.releaseSnapshotCoverage(app.ID, now))
	if errors.Is(err, errAutomaticSnapshotCoveragePending) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.SaveAutomaticReleasePerformanceSnapshot(ctx, handoff, summary, evidence)
}

type releaseSnapshotCompletenessReader interface {
	RequestTelemetryCaptureCompleteness(ctx context.Context, appID string, from, until time.Time) ([]string, error)
}

func (s *server) releaseSnapshotCoverage(appID string, asOf time.Time) debugcompare.SnapshotCoverage {
	reader, _ := s.store.(requestAnalyticsCompletenessReader)
	return func(ctx context.Context, from, until time.Time) (bool, error) {
		return checkAutomaticSnapshotCoverage(ctx, reader, appID, from, until, asOf)
	}
}

// Performance comparisons use raw request telemetry. Coverage must describe the
// full retained window, including the period in which gateway rows settle.
func checkAutomaticSnapshotCoverage(ctx context.Context, reader requestAnalyticsCompletenessReader, appID string, from, until, asOf time.Time) (bool, error) {
	if until.After(asOf.Add(-api.RequestAnalyticsSettleLag)) {
		return false, errAutomaticSnapshotCoveragePending
	}
	if reader == nil {
		return false, nil
	}
	read := reader.RequestTelemetryCompleteness
	if captureReader, ok := reader.(releaseSnapshotCompletenessReader); ok {
		read = captureReader.RequestTelemetryCaptureCompleteness
	}
	gaps, err := read(ctx, appID, from, until)
	switch {
	case err != nil:
		return false, err
	case slices.Contains(gaps, "telemetry_window_incomplete"):
		return false, nil
	case slices.Contains(gaps, "telemetry_ingestion_pending"):
		return false, errAutomaticSnapshotCoveragePending
	default:
		// A settled window with missing historical proof can still be
		// recorded. Missing proof does not establish lost requests.
		return len(gaps) == 0, nil
	}
}

func (s *server) releasePerformanceCaptureRetention(ctx context.Context, app state.App) (int, error) {
	if s.releasePerformanceCaptureEnabled == nil || !s.releasePerformanceCaptureEnabled() {
		return 0, nil
	}
	account, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return 0, err
	}
	limits := api.MustLimitsFor(account.Plan)
	if !limits.DebugTelemetryEnabled || !s.capabilityEnabledFor("production-debugger", account, app) {
		return 0, nil
	}
	return limits.DebugTelemetryRetentionDays, nil
}

func (s *server) releasePerformanceCaptureStatus(ctx context.Context, app state.App, targetID string) (*api.ReleasePerformanceCaptureStatus, error) {
	automatic, ok := s.store.(state.AutomaticReleasePerformanceSnapshotStore)
	if !ok {
		return nil, nil
	}
	saved, err := automatic.ReadAutomaticReleasePerformanceSnapshot(ctx, app.ID, targetID)
	if err == nil {
		return &saved, nil
	}
	if !errors.Is(err, state.ErrNotFound) {
		return nil, err
	}
	receipts, ok := s.store.(state.DeploymentFirstTrafficStore)
	if !ok {
		return nil, nil
	}
	target, err := s.store.DeploymentByID(ctx, targetID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && target.AppID != app.ID) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	receipt, err := receipts.DeploymentFirstTraffic(ctx, targetID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(receipt.ServingBefore) != 1 || receipt.ServingBefore[0].DeploymentID == targetID {
		return nil, nil
	}
	handoff := debugcompare.RecordedCutover(receipt.ServingBefore[0].DeploymentID, receipt)
	if handoff.IsZero() {
		return nil, nil
	}
	days, err := s.releasePerformanceCaptureRetention(ctx, app)
	if err != nil {
		return nil, err
	}
	capture := debugcompare.AutomaticCaptureTiming(handoff, time.Now().UTC(), days)
	if capture.Status == api.ReleasePerformanceCaptureWaiting || capture.Status == api.ReleasePerformanceCapturePending {
		coverage, err := automatic.ReadDirectReleaseHandoffCoverage(ctx, app.ID, targetID)
		if err != nil {
			return nil, err
		}
		if !coverage.BaselineCovered || !coverage.TargetCovered {
			capture.Status = api.ReleasePerformanceCaptureUnavailable
		}
	}
	return &capture, nil
}
