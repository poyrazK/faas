package apidserver

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type scheduledCacheStageReader interface {
	ReadScheduledCacheStage(context.Context, state.ScheduledRelease) (state.ScheduledCacheStage, error)
}

type scheduledCachePrestages interface {
	ListScheduledCachePrestages(context.Context, time.Time, int) ([]state.ScheduledRelease, error)
	ClaimScheduledCachePrestage(context.Context, string, string, time.Time) (bool, error)
	scheduledCacheClaims
}

func (s *server) runScheduledCachePrestageWorker(ctx context.Context, store state.ScheduledReleaseStore, prestages scheduledCachePrestages) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if s.platformReleasePauseProblem() == nil {
			bounded, cancel := context.WithTimeout(ctx, 25*time.Second)
			s.startUpcomingCachePrestages(bounded, store, prestages)
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) startUpcomingCachePrestages(ctx context.Context, store state.ScheduledReleaseStore, prestages scheduledCachePrestages) {
	upcoming, err := prestages.ListScheduledCachePrestages(ctx, time.Now().UTC(), api.ScheduledReleaseBatch)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("scheduled cache: list advance preparations", "err", err)
		}
		return
	}
	for _, sr := range upcoming {
		if ctx.Err() != nil {
			return
		}
		if err := s.runScheduledReleaseAttempt(ctx, store, sr, time.Now().UTC(), nil, scheduledCachePrestage); err != nil && ctx.Err() == nil {
			s.log.Warn("scheduled cache: prepare before cutover", "schedule", sr.ID, "err", err)
		}
	}
}

func (s *server) prestageScheduledCache(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, now time.Time) error {
	prestages, ok := store.(scheduledCachePrestages)
	remaining := sr.ReleaseAt.Sub(now)
	if !ok || remaining < api.CachePreflightRouteTimeout+time.Second {
		return nil
	}
	budget := min(remaining, api.CachePreflightTimeout)
	if deadline, bounded := ctx.Deadline(); bounded && time.Until(deadline) < budget {
		return nil // Leave the candidate for another worker or the next pass.
	}
	claim := uuid.NewString()
	acquired, err := prestages.ClaimScheduledCachePrestage(ctx, sr.ID, claim, now)
	if err != nil || !acquired {
		return err
	}
	defer s.releaseScheduledCacheClaim(ctx, prestages, sr.ID, claim)

	capture, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// Gateways stage a saved batch asynchronously. Readiness is observed on
	// the schedule and checked again when the due worker commits traffic.
	_, _ = s.captureCacheForTrafficChange(capture, app, sr.DeploymentID, sr.CachePreparation.PlanVersion, claim, sr.ID)
	return nil
}

func (s *server) releaseScheduledCacheClaim(ctx context.Context, store scheduledCacheClaims, scheduleID, claimID string) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := store.ReleaseScheduledCachePreparationClaim(releaseCtx, scheduleID, claimID); err != nil {
		s.log.Warn("scheduled releases: release cache claim", "schedule", scheduleID, "err", err)
	}
}

func (s *server) recordScheduledCacheDelay(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, reason string) {
	if sr.CachePreparation.PlanVersion == "" || sr.CacheCutoverDelayReason != "" {
		return
	}
	if delays, ok := store.(interface {
		RecordScheduledCacheCutoverDelay(context.Context, string, string) error
	}); ok {
		if err := delays.RecordScheduledCacheCutoverDelay(ctx, sr.ID, reason); err != nil && ctx.Err() == nil {
			s.log.Warn("scheduled releases: record cache cutover delay", "schedule", sr.ID, "err", err)
		}
	}
}

func scheduledCacheStagingView(sr state.ScheduledRelease, stage state.ScheduledCacheStage) *api.ScheduledCacheStaging {
	progress := &api.ScheduledCacheStaging{State: "waiting"}
	if stage.Fence.StageID != "" {
		if !stage.Progress.Prepared || !stage.Fence.ExpiresAt.After(sr.ReleaseAt.Add(api.CachePreparationMinRemaining)) {
			progress.State = "refresh_needed"
			return progress
		}
		progress.FreshUntil = &stage.Fence.ExpiresAt
		progress.ReadyGateways, progress.ServingGateways = stage.Progress.ReadyGateways, stage.Progress.ServingGateways
		progress.State = "staging"
		if stage.Progress.AllReady() {
			progress.State = "ready"
		}
	} else if sr.CachePreparationInProgress {
		progress.State = "preparing"
	} else if sr.CachePrestageAttempted {
		progress.State = "refresh_needed"
	}
	return progress
}
