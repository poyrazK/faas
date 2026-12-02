package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

type cachePreflightInspector interface {
	InspectCandidateCacheRoute(context.Context, gateway.App, gateway.Target, string, string, string) api.DeploymentCachePreflightRoute
}

type cachePreflightPreparer interface {
	PrepareCandidateCacheRoutes(context.Context, gateway.App, gateway.Target, deploymentcheck.CachePreflightTarget) ([]api.DeploymentCachePreflightRoute, []byte, time.Time, error)
}

type cachePreparationStore interface {
	GetCacheDeployPlanSnapshot(context.Context, string) (api.CacheDeployPlan, []state.ResponseCachePublicationRoute, error)
	GetCachePreparationBaseline(context.Context, string, string, string) (int64, error)
	SaveCachePreparation(context.Context, string, string, string, int64, []byte, time.Time, bool, ...state.CacheStageIdentity) (time.Time, error)
}

// CachePreflight serves the owner-authorized check and explicit start on the
// private listener. Both operations select the exact candidate.
func (c deploymentResponseChecker) CachePreflight(w http.ResponseWriter, r *http.Request, inspector cachePreflightInspector) {
	w.Header().Set("Cache-Control", "no-store")
	const prefix = "/v1/internal/apps/"
	suffix := "/cache-preflight"
	start := strings.HasSuffix(r.URL.Path, suffix+"/start")
	prepare := strings.HasSuffix(r.URL.Path, suffix+"/prepare")
	if start {
		suffix += "/start"
	} else if prepare {
		suffix += "/prepare"
	}
	slug := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, prefix), suffix)
	query := r.URL.Query()
	deploymentID := query.Get("deployment_id")
	if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, prefix) || !strings.HasSuffix(r.URL.Path, suffix) ||
		!api.ValidAppSlug(slug) || len(query) != 1 || len(query["deployment_id"]) != 1 || !api.ValidDeploymentResponseCheckID(deploymentID) {
		c.problem(w, http.StatusBadRequest, "invalid_request", "one app slug and candidate deployment ID are required")
		return
	}
	if c.store == nil || c.picker == nil || start && c.ensure == nil || !start && inspector == nil {
		c.problem(w, http.StatusServiceUnavailable, "cache_preflight_unavailable", "the cache check is unavailable")
		return
	}
	var input deploymentcheck.CachePreflightTarget
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.CachePreflightMaxWireBytes))
	decoder.DisallowUnknownFields()
	var extra any
	if decoder.Decode(&input) != nil || !input.Valid() || (start || prepare) && input.PlanVersion == "" || input.PromotionOnly && !prepare ||
		input.CanaryStep != nil && (start || prepare != input.PromotionOnly) ||
		input.ScheduleID != "" && !input.PromotionOnly && !start || decoder.Decode(&extra) != io.EOF {
		c.problem(w, http.StatusBadRequest, "invalid_request", "one bounded cache check with exact paths is required")
		return
	}
	timeout, writeTimeout := api.CachePreflightTimeout, api.CachePreflightTimeout
	if start {
		timeout, writeTimeout = api.CachePreflightStartWorkTimeout, api.CachePreflightStartTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	// Reserve time after the bounded start to report an expired wait.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeTimeout))
	app, err := c.store.AppByID(ctx, input.AppID)
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	if app.ID != input.AppID || app.Slug != slug {
		c.targetProblem(w, state.ErrConflict)
		return
	}
	checkCandidate := func() (state.Deployment, error) {
		if input.CanaryStep != nil && !input.PromotionOnly {
			return deploymentcheck.ActiveCacheCanary(ctx, c.store, app, deploymentID, *input.CanaryStep)
		}
		return deploymentcheck.CacheCandidateForPreparation(ctx, c.store, app, deploymentID, input.CanaryStep)
	}
	deployment, err := checkCandidate()
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	if start || prepare || input.CanaryStep != nil {
		if err := c.validateCacheStartPlan(ctx, app.ID, input.PlanVersion); err != nil {
			c.writeCacheCandidateStartError(w, err)
			return
		}
	}
	resolved, found, err := (pgRouter{store: c.store}).toAppWithDeployment(ctx, app, &deployment)
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	if !found || resolved.Plan == api.PlanFree || resolved.SecurityQuarantined || resolved.EnvironmentNotReady || resolved.AccountAbuseHeld ||
		resolved.AccountStatus == "suspended" || resolved.AccountStatus == "deleted_pending" {
		c.targetProblem(w, state.ErrConflict)
		return
	}
	pick, err := c.pickCacheCandidate(ctx, app.ID, deployment.ID)
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	if start {
		if err := c.validateScheduledCacheCandidateStart(ctx, input, deployment.ID); err != nil {
			c.writeCacheCandidateStartError(w, err)
			return
		}
		outcome := api.ScheduledCacheCandidateAlreadyRunning
		if !pick.OK {
			outcome = api.ScheduledCacheCandidateStarted
			resolved.Scope = deployment.Scope
			if resolved.Scope == "" {
				resolved.Scope = api.DefaultEnvScope
			}
			if err := c.ensure(ctx, resolved, deployment.ID); err != nil {
				c.writeCacheCandidateStartError(w, err)
				return
			}
			pick, err = c.waitForCacheCandidate(ctx, app.ID, deployment.ID)
			if err != nil || !pick.OK {
				if err == nil {
					err = context.DeadlineExceeded
				}
				c.writeCacheCandidateStartError(w, err)
				return
			}
		}
		if _, err := deploymentcheck.CacheCandidate(ctx, c.store, app, deployment.ID); err != nil {
			c.writeCacheCandidateStartError(w, err)
			return
		}
		if err := c.validateCacheStartPlan(ctx, app.ID, input.PlanVersion); err != nil {
			c.writeCacheCandidateStartError(w, err)
			return
		}
		if input.ScheduleID != "" {
			w.Header().Set(deploymentcheck.CacheCandidateStartHeader, outcome)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !pick.OK && input.PlanVersion != "" {
		// The check may reach a peer whose target updates are still arriving.
		pick, err = c.waitForCacheCandidate(ctx, app.ID, deployment.ID)
		if err != nil {
			c.targetProblem(w, err)
			return
		}
	}
	evidence := deploymentcheck.CachePreflightEvidence{AppID: app.ID, DeploymentID: deployment.ID}
	if prepare && pick.OK {
		c.prepareCandidateCache(w, ctx, app, resolved, pick.Target, input, inspector, &evidence)
		return
	}
	for _, route := range input.Routes {
		row := api.DeploymentCachePreflightRoute{Path: route.Path, Result: api.CachePreflightWaiting, Reason: "candidate_not_running"}
		if pick.OK {
			row = inspector.InspectCandidateCacheRoute(ctx, resolved, pick.Target, input.Host, route.Path, route.RuleID)
		}
		evidence.Routes = append(evidence.Routes, row)
	}
	if _, err := checkCandidate(); err != nil {
		c.targetProblem(w, err)
		return
	}
	if input.CanaryStep != nil {
		if err := c.validateCacheStartPlan(ctx, app.ID, input.PlanVersion); err != nil {
			c.writeCacheCandidateStartError(w, err)
			return
		}
	}
	if pick.OK {
		if err := c.validateRunningResponseInstance(ctx, pick.Target, app.ID); err != nil {
			c.targetProblem(w, err)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(evidence)
}

func (c deploymentResponseChecker) prepareCandidateCache(w http.ResponseWriter, ctx context.Context, app state.App, resolved gateway.App, target gateway.Target, input deploymentcheck.CachePreflightTarget, inspector cachePreflightInspector, evidence *deploymentcheck.CachePreflightEvidence) {
	preparer, canPrepare := inspector.(cachePreflightPreparer)
	store, canSave := c.store.(cachePreparationStore)
	if !canPrepare || !canSave {
		c.problem(w, http.StatusServiceUnavailable, "cache_preflight_unavailable", "cache preparation is unavailable")
		return
	}
	plan, routes, err := store.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	if plan.Version != input.PlanVersion || plan.Host != input.Host || len(routes) != len(input.Routes) {
		c.writeCacheCandidateStartError(w, deploymentcheck.ErrCachePreflightPlanChanged)
		return
	}
	for i, route := range routes {
		if route.RuleID != input.Routes[i].RuleID || route.Path != input.Routes[i].Path {
			c.writeCacheCandidateStartError(w, deploymentcheck.ErrCachePreflightPlanChanged)
			return
		}
	}
	var baseline int64
	if input.CanaryStep == nil {
		baseline, err = store.GetCachePreparationBaseline(ctx, app.ID, target.DeploymentID, input.PlanVersion)
	} else {
		canary, ok := c.store.(interface {
			GetCanaryCachePreparationBaseline(context.Context, string, string, string, string, int) (int64, error)
		})
		if !ok {
			c.problem(w, http.StatusServiceUnavailable, "cache_preflight_unavailable", "canary cache preparation is unavailable")
			return
		}
		baseline, err = canary.GetCanaryCachePreparationBaseline(ctx, app.ID, target.DeploymentID, input.PlanVersion, input.AttemptID, *input.CanaryStep)
	}
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	rows, payload, expires, err := preparer.PrepareCandidateCacheRoutes(ctx, resolved, target, input)
	if err != nil {
		c.targetProblem(w, err)
		return
	}
	if _, err := deploymentcheck.CacheCandidateForPreparation(ctx, c.store, app, target.DeploymentID, input.CanaryStep); err != nil {
		c.targetProblem(w, err)
		return
	}
	if err := c.validateRunningResponseInstance(ctx, target, app.ID); err != nil {
		c.targetProblem(w, err)
		return
	}
	evidence.Routes = rows
	if len(payload) != 0 {
		var staging []state.CacheStageIdentity
		if input.StageID != "" {
			staging = append(staging, state.CacheStageIdentity{StageID: input.StageID, AttemptID: input.AttemptID, ScheduleID: input.ScheduleID, CanaryStep: input.CanaryStep})
		}
		until, err := store.SaveCachePreparation(ctx, app.ID, target.DeploymentID, input.PlanVersion, baseline, payload, expires, input.PromotionOnly, staging...)
		if err != nil {
			c.targetProblem(w, err)
			return
		}
		if !until.IsZero() {
			evidence.PreparedUntil = &until
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(evidence)
}

func (c deploymentResponseChecker) pickCacheCandidate(ctx context.Context, appID, deploymentID string) (gateway.PickResult, error) {
	pick := c.picker.PickForDeployment(appID, deploymentID)
	if !pick.OK {
		return pick, nil
	}
	if pick.Target.AppID != appID || pick.Target.DeploymentID != deploymentID {
		return gateway.PickResult{}, state.ErrConflict
	}
	err := c.validateRunningResponseInstance(ctx, pick.Target, appID)
	if errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
		return gateway.PickResult{}, nil
	}
	return pick, err
}

func (c deploymentResponseChecker) waitForCacheCandidate(ctx context.Context, appID, deploymentID string) (gateway.PickResult, error) {
	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		pick, err := c.pickCacheCandidate(wait, appID, deploymentID)
		if wait.Err() != nil {
			return gateway.PickResult{}, ctx.Err()
		}
		if pick.OK || err != nil {
			return pick, err
		}
		select {
		case <-wait.Done():
			return gateway.PickResult{}, ctx.Err()
		case <-tick.C:
		}
	}
}

func (c deploymentResponseChecker) validateScheduledCacheCandidateStart(ctx context.Context, input deploymentcheck.CachePreflightTarget, deploymentID string) error {
	if input.ScheduleID == "" {
		return nil
	}
	store, ok := c.store.(interface {
		ValidateScheduledCacheCandidateStart(context.Context, string, string, string, string, string) (bool, error)
	})
	if !ok {
		return api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
	}
	allowed, err := store.ValidateScheduledCacheCandidateStart(ctx, input.ScheduleID, input.AttemptID, input.AppID, deploymentID, input.PlanVersion)
	if err != nil {
		return err
	}
	if !allowed {
		return state.ErrConflict
	}
	return nil
}

func (c deploymentResponseChecker) validateCacheStartPlan(ctx context.Context, appID, version string) error {
	store, ok := c.store.(interface {
		GetCacheDeployPlan(context.Context, string) (api.CacheDeployPlan, error)
	})
	if !ok {
		return api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
	}
	plan, err := store.GetCacheDeployPlan(ctx, appID)
	if err != nil {
		return err
	}
	if !plan.Enabled || plan.Version != version {
		return deploymentcheck.ErrCachePreflightPlanChanged
	}
	return nil
}

func (c deploymentResponseChecker) writeCacheCandidateStartError(w http.ResponseWriter, err error) {
	var problem *api.Problem
	switch {
	case errors.Is(err, deploymentcheck.ErrCachePreflightPlanChanged):
		c.problem(w, http.StatusConflict, api.CodeCachePreflightPlanChanged, "the saved refresh plan changed")
		return
	case errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrConflict):
		c.targetProblem(w, err)
		return
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, gateway.ErrWakeQueueWaitTimeout):
		problem = api.CacheCandidateStartProblem(api.CodeCacheCandidateStartTimeout)
	case errors.Is(err, gateway.ErrQueueFull), errors.Is(err, gateway.ErrWakeAdmissionQueueFull):
		problem = api.CacheCandidateStartProblem(api.CodeCacheCandidateStartCapacity)
	case errors.As(err, &problem):
		switch problem.Code {
		case api.CodeCapacity, api.CodeAppConcurReached, api.CodePlanLimitConcur, api.CodeWaitForWarm,
			api.CodeColdWakeRateLimited, api.CodeConcurrencyQueueFull:
			problem = api.CacheCandidateStartProblem(api.CodeCacheCandidateStartCapacity)
		case api.CodeConcurrencyQueueTimeout:
			problem = api.CacheCandidateStartProblem(api.CodeCacheCandidateStartTimeout)
		default:
			problem = api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
		}
	default:
		problem = api.CacheCandidateStartProblem(api.CodeCacheCandidateStartFailed)
	}
	api.WriteProblem(w, problem)
}
