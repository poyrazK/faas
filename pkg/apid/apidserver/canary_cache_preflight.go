package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

type canaryCachePreflightStore interface {
	ClaimCanaryCachePreflight(context.Context, string, string) (state.CanaryCacheWork, error)
	FinishCanaryCachePreflight(context.Context, state.CanaryCacheWork, *api.DeploymentCachePreflight, bool) error
	ReadCanaryCachePreflight(context.Context, string) (*api.DeploymentCachePreflight, error)
	CanaryCacheFinalStepStats(context.Context) (int64, int64, error)
}

func (s *server) runCanaryCachePreflightWorker(ctx context.Context) {
	store, ok := s.store.(canaryCachePreflightStore)
	if !ok {
		return
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var nextMetricRead time.Time
	for {
		if now := time.Now(); !now.Before(nextMetricRead) {
			bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
			total, held, err := store.CanaryCacheFinalStepStats(bounded)
			cancel()
			if err == nil {
				s.releaseMetrics.CanaryCacheFinalSteps(total, held)
			} else if ctx.Err() == nil {
				s.log.Warn("read final canary cache hold counts", "err", err)
			}
			s.readRollbackCacheOutcomes(ctx)
			nextMetricRead = now.Add(time.Minute)
		}
		if !s.platformReleasePaused() {
			bounded, cancel := context.WithTimeout(ctx, api.CachePreflightTimeout)
			work, err := store.ClaimCanaryCachePreflight(bounded, "", "")
			if err == nil {
				app, err := s.store.AppByID(bounded, work.AppID)
				if err == nil {
					_, _ = s.runCanaryCachePreflight(bounded, store, app, work)
				}
			} else if !errors.Is(err, state.ErrNotFound) && bounded.Err() == nil {
				s.log.Warn("claim early canary cache check", "err", err)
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

func (s *server) runCanaryCachePreflight(ctx context.Context, store canaryCachePreflightStore, app state.App, work state.CanaryCacheWork) (*api.DeploymentCachePreflight, *api.Problem) {
	result, problem := s.inspectCanaryCache(ctx, app, work)
	retry := problem != nil && problem.Status >= http.StatusInternalServerError ||
		result != nil && slices.ContainsFunc(result.Routes, func(route api.DeploymentCachePreflightRoute) bool {
			return route.Result == api.CachePreflightWaiting || route.Reason == "response_unavailable"
		})
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := store.FinishCanaryCachePreflight(finish, work, result, retry); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return nil, cacheCanaryStageChanged()
		}
		s.log.Warn("record early canary cache check", "deployment", work.DeploymentID, "err", err)
		return nil, api.ErrCapacity("canary cache check")
	}
	return result, problem
}

func (s *server) inspectCanaryCache(ctx context.Context, app state.App, work state.CanaryCacheWork) (*api.DeploymentCachePreflight, *api.Problem) {
	if _, err := deploymentcheck.ActiveCacheCanary(ctx, s.store, app, work.DeploymentID, work.Step); err != nil {
		return nil, cacheCanaryStageChanged()
	}
	plans, ok := optional.As[cacheDeployPlanSnapshotStore](s.store)
	if !ok {
		return nil, api.ErrCapacity("canary cache check")
	}
	plan, routes, err := plans.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		return nil, api.ErrCapacity("canary cache check")
	}
	if !plan.Enabled || plan.Version != work.PlanVersion || plan.CanaryPreparationPolicy == "" {
		return nil, cachePreflightPlanChanged()
	}
	if problem := s.checkCachePreflightPlan(ctx, app, plan, routes); problem != nil {
		return nil, problem
	}
	target := deploymentcheck.CachePreflightTarget{
		AppID: app.ID, Host: plan.Host, PlanVersion: plan.Version, CanaryStep: &work.Step,
	}
	for _, route := range routes {
		target.Routes = append(target.Routes, deploymentcheck.CachePreflightRoute{RuleID: route.RuleID, Path: route.Path})
	}
	rows, err := responsecheck.CheckCachePreflight(ctx, s.gatewayControlURL(ctx), app.Slug, work.DeploymentID, target)
	if errors.Is(err, deploymentcheck.ErrCachePreflightPlanChanged) {
		return nil, cachePreflightPlanChanged()
	}
	if err != nil {
		return nil, api.ErrCapacity("canary cache check")
	}
	if problem := s.checkCachePreflightPlan(ctx, app, plan, routes); problem != nil {
		return nil, problem
	}
	return &api.DeploymentCachePreflight{
		DeploymentID: work.DeploymentID, PlanVersion: work.PlanVersion, Host: plan.Host, CheckedAt: time.Now().UTC(), Routes: rows,
	}, nil
}

func (s *server) checkRunningCanaryCache(w http.ResponseWriter, ctx context.Context, app state.App, dep state.Deployment, requestedVersion string) {
	if _, err := deploymentcheck.ActiveCacheCanary(ctx, s.store, app, dep.ID, dep.CanaryStep); err != nil {
		api.WriteProblem(w, cacheCanaryStageChanged())
		return
	}
	store, ok := s.store.(canaryCachePreflightStore)
	plans, hasPlans := optional.As[cacheDeployPlanSnapshotStore](s.store)
	if !ok || !hasPlans {
		api.WriteProblem(w, api.ErrCapacity("canary cache check"))
		return
	}
	plan, _, err := plans.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("canary cache check"))
		return
	}
	if !plan.Enabled || plan.CanaryPreparationPolicy == "" || requestedVersion != "" && requestedVersion != plan.Version {
		api.WriteProblem(w, cachePreflightPlanChanged())
		return
	}
	work, err := store.ClaimCanaryCachePreflight(ctx, dep.ID, plan.Version)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache check unavailable",
			"Refresh the rollout and try again in a few seconds. A check may already be running."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("canary cache check"))
		return
	}
	result, problem := s.runCanaryCachePreflight(ctx, store, app, work)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func cacheCanaryStageChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Canary stage changed",
		"Refresh the rollout to check the running canary again.")
}
