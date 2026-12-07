package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	"github.com/onebox-faas/faas/pkg/state"
)

type canaryCacheWorkerStore interface {
	ClaimCanaryCachePreparation(context.Context) (state.CanaryCacheWork, error)
	FinishCanaryCachePreparation(context.Context, state.CanaryCacheWork, state.PreparedCacheFence, string) error
}

const (
	canaryCachePrestageLead  = 30 * time.Second
	canaryCachePrestageBatch = 32
)

type canaryCachePrestageStore interface {
	ListCanaryCachePrestageCandidates(context.Context, string, int) ([]state.CanaryCachePrestageCandidate, error)
	QueueCanaryCachePrestage(context.Context, state.CanaryCachePrestageCandidate) error
}

func (s *server) runCanaryCacheWorker(ctx context.Context) {
	store, ok := s.store.(canaryCacheWorkerStore)
	if !ok {
		return
	}
	prestages, _ := s.store.(canaryCachePrestageStore)
	var after string
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if !s.platformReleasePaused() {
			if prestages != nil {
				bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
				next, err := queueDueCanaryCachePrestage(bounded, prestages, after, time.Now())
				cancel()
				after = next
				if err != nil && ctx.Err() == nil {
					s.log.Warn("queue canary cache prestage", "err", err)
				}
			}
			bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := s.prepareNextCanaryCache(bounded, store)
			if err != nil && !errors.Is(err, state.ErrNotFound) && bounded.Err() == nil {
				s.log.Warn("canary cache preparation", "err", err)
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func queueDueCanaryCachePrestage(ctx context.Context, store canaryCachePrestageStore, after string, now time.Time) (string, error) {
	candidates, err := store.ListCanaryCachePrestageCandidates(ctx, after, canaryCachePrestageBatch)
	if err != nil {
		return after, err
	}
	for _, candidate := range candidates {
		after = candidate.Deployment.ID
		if canaryCachePrestageDue(candidate.Deployment, now) {
			if err := store.QueueCanaryCachePrestage(ctx, candidate); !errors.Is(err, state.ErrNotFound) {
				return after, err
			}
		}
	}
	if len(candidates) < canaryCachePrestageBatch {
		return "", nil
	}
	return after, nil
}

func canaryCachePrestageDue(dep state.Deployment, now time.Time) bool {
	if dep.CanaryStepStartedAt == nil || now.Before(*dep.CanaryStepStartedAt) {
		return false
	}
	preset, err := persistedCanaryPreset(dep)
	if err != nil || dep.CanaryTotalSteps != preset.TotalSteps() || dep.CanaryStep != preset.TotalSteps()-2 {
		return false
	}
	stage, ok := preset.StageAt(dep.CanaryStep)
	if !ok || stage.Duration <= 0 {
		return false
	}
	dwell := stage.Duration
	if stage.MinDuration > 0 {
		dwell = stage.MinDuration
	}
	return !now.Before(dep.CanaryStepStartedAt.Add(dwell - canaryCachePrestageLead))
}

func (s *server) prepareNextCanaryCache(ctx context.Context, store canaryCacheWorkerStore) error {
	work, err := store.ClaimCanaryCachePreparation(ctx)
	if err != nil {
		return err
	}
	fence, problem := s.prepareCanaryCache(ctx, work)
	detail := ""
	if problem != nil {
		detail = schedule.ClipDetail(problem.Detail)
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return store.FinishCanaryCachePreparation(finish, work, fence, detail)
}

func (s *server) prepareCanaryCache(ctx context.Context, work state.CanaryCacheWork) (state.PreparedCacheFence, *api.Problem) {
	app, err := s.store.AppByID(ctx, work.AppID)
	if err != nil {
		return state.PreparedCacheFence{}, preparedCachePromotionProblem("Gregale could not read the production app for this canary.")
	}
	target, problem := s.cachePreparationTargetForCanary(ctx, app, work.DeploymentID, work.PlanVersion, &work.Step)
	if problem != nil {
		return state.PreparedCacheFence{}, problem
	}
	fence, problem := s.capturePreparedCacheTarget(ctx, app, work.DeploymentID, target, work.AttemptID, "")
	if problem != nil {
		return fence, problem
	}
	staging, ok := s.store.(cacheStagingProgressStore)
	if !ok {
		return state.PreparedCacheFence{}, preparedCachePromotionProblem("Gateway readiness is unavailable.")
	}
	if problem := waitForCacheStaging(ctx, staging, app.ID, work.DeploymentID, fence.StageID); problem != nil {
		now := time.Now()
		if !fence.ExpiresAt.After(now.Add(api.CachePreparationMinRemaining)) {
			problem.Detail = api.CanaryCacheExpiryDetail(fence.ExpiresAt, now)
		}
		return state.PreparedCacheFence{}, problem
	}
	return fence, nil
}

func (s *server) canaryCachePreparationView(ctx context.Context, dep state.Deployment) *api.CanaryCachePreparation {
	store, ok := s.store.(interface {
		CanaryCachePreparation(context.Context, state.Deployment) (*api.CanaryCachePreparation, error)
	})
	if !ok || dep.CanaryTotalSteps == 0 || !state.IsProductionRoutingScope(dep.Scope) {
		return nil
	}
	view, err := store.CanaryCachePreparation(ctx, dep)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		s.log.Warn("read canary cache preparation", "deployment", dep.ID, "err", err)
	}
	return view
}
