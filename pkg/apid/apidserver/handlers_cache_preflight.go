package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

type cacheDeployPlanSnapshotStore interface {
	GetCacheDeployPlanSnapshot(context.Context, string) (api.CacheDeployPlan, []state.ResponseCachePublicationRoute, error)
}

func (s *server) checkDeploymentCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.runDeploymentCachePreflight(w, r, acct, "check")
}

func (s *server) startDeploymentCacheCandidate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.runDeploymentCachePreflight(w, r, acct, "start")
}

func (s *server) prepareDeploymentCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.runDeploymentCachePreflight(w, r, acct, "prepare")
}

func (s *server) runDeploymentCachePreflight(w http.ResponseWriter, r *http.Request, acct state.Account, action string) {
	start := action == "start"
	app, _, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	planVersion, err := cachePreflightRequestedPlan(r, action != "check")
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	id := r.PathValue("deployment")
	if !api.ValidDeploymentResponseCheckID(id) {
		s.notFound(w, "no such production candidate")
		return
	}
	store, ok := optional.As[cacheDeployPlanSnapshotStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("candidate cache check"))
		return
	}
	timeout := api.CachePreflightTimeout
	if start {
		timeout = api.CachePreflightStartTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	deployment, err := deploymentcheck.CacheCandidate(ctx, s.store, app, id)
	if action == "check" && errors.Is(err, state.ErrConflict) && deployment.TrafficPercent > 0 && deployment.TrafficPercent < 100 {
		s.checkRunningCanaryCache(w, ctx, app, deployment, planVersion)
		return
	}
	if err != nil {
		s.writeCachePreflightCandidateError(w, err)
		return
	}
	plan, routes, err := store.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("candidate cache check"))
		return
	}
	if !plan.Enabled {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache refresh plan required", "Save a production cache refresh plan before checking this release."))
		return
	}
	if planVersion != "" && plan.Version != planVersion {
		api.WriteProblem(w, cachePreflightPlanChanged())
		return
	}
	if problem := s.checkCachePreflightPlan(ctx, app, plan, routes); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	target := deploymentcheck.CachePreflightTarget{AppID: app.ID, Host: plan.Host, PlanVersion: planVersion}
	for _, route := range routes {
		target.Routes = append(target.Routes, deploymentcheck.CachePreflightRoute{RuleID: route.RuleID, Path: route.Path})
	}
	var rows []api.DeploymentCachePreflightRoute
	var preparedUntil *time.Time
	gatewayURL := s.gatewayControlURL(ctx)
	if start {
		err = responsecheck.StartCachePreflightCandidate(ctx, gatewayURL, app.Slug, deployment.ID, target)
	} else if action == "prepare" {
		var evidence deploymentcheck.CachePreflightEvidence
		evidence, err = responsecheck.PrepareCachePreflight(ctx, gatewayURL, app.Slug, deployment.ID, target)
		rows, preparedUntil = evidence.Routes, evidence.PreparedUntil
	} else {
		rows, err = responsecheck.CheckCachePreflight(ctx, gatewayURL, app.Slug, deployment.ID, target)
	}
	if err != nil {
		s.writeCachePreflightCandidateError(w, err)
		return
	}
	if _, err := deploymentcheck.CacheCandidate(ctx, s.store, app, deployment.ID); err != nil {
		s.writeCachePreflightCandidateError(w, err)
		return
	}
	current, currentRoutes, err := store.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("candidate cache check"))
		return
	}
	if !current.Enabled || current.Version != plan.Version {
		api.WriteProblem(w, cachePreflightPlanChanged())
		return
	}
	if problem := s.checkCachePreflightPlan(ctx, app, current, currentRoutes); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if start {
		if s.log != nil {
			s.log.Info("production cache candidate ready after explicit start", "app_id", app.ID, "deployment_id", deployment.ID)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.log != nil {
		var attention, waiting int
		for _, row := range rows {
			switch row.Result {
			case api.CachePreflightNeedsAttention:
				attention++
			case api.CachePreflightWaiting:
				waiting++
			}
		}
		s.log.Info("production cache candidate checked", "app_id", app.ID, "deployment_id", deployment.ID,
			"route_count", len(rows), "needs_attention", attention, "waiting", waiting, "expected_plan_version", planVersion != "")
	}
	if action == "check" {
		if metadata, ok := store.(interface {
			GetCachePreparationExpiry(context.Context, string, string, string) (time.Time, error)
		}); ok {
			until, err := metadata.GetCachePreparationExpiry(ctx, app.ID, deployment.ID, plan.Version)
			if err == nil && !until.IsZero() {
				preparedUntil = &until
			}
		}
	}
	writeJSON(w, http.StatusOK, api.DeploymentCachePreflight{
		DeploymentID: deployment.ID, PlanVersion: plan.Version, Host: plan.Host, CheckedAt: time.Now().UTC(), Routes: rows, PreparedUntil: preparedUntil,
	})
}

func cachePreflightRequestedPlan(r *http.Request, requireVersion bool) (string, error) {
	if requireVersion {
		var input api.StartDeploymentCacheCandidateRequest
		if r.URL.RawQuery != "" || decodeJSONSized(r, &input, 1<<10) != nil || !api.ValidCachePreflightPlanVersion(input.PlanVersion) {
			return "", errors.New("send the saved plan version from the cache check")
		}
		return input.PlanVersion, nil
	}
	if r.ContentLength != 0 {
		return "", errors.New("the cache check uses the saved routes and takes no request body")
	}
	if r.URL.RawQuery == "" {
		return "", nil
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	version := query.Get("plan_version")
	if err != nil || len(query) != 1 || len(query["plan_version"]) != 1 || !api.ValidCachePreflightPlanVersion(version) {
		return "", errors.New("use one saved plan version from the cache check")
	}
	return version, nil
}

func (s *server) checkCachePreflightPlan(ctx context.Context, app state.App, plan api.CacheDeployPlan, saved []state.ResponseCachePublicationRoute) *api.Problem {
	current, problem := s.cacheDeploymentPlanRoutes(ctx, app, &plan)
	if problem != nil {
		if problem.Status >= 500 {
			return problem
		}
		return cachePreflightPlanChanged()
	}
	if !slices.EqualFunc(saved, current, func(a, b state.ResponseCachePublicationRoute) bool {
		return a.RuleID == b.RuleID && a.Path == b.Path && a.RuleUpdatedAt.Equal(b.RuleUpdatedAt)
	}) {
		return cachePreflightPlanChanged()
	}
	return nil
}

func cachePreflightPlanChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache refresh plan changed", "Review the selected cache rules and save the production refresh plan before checking again.")
}

func (s *server) writeCachePreflightCandidateError(w http.ResponseWriter, err error) {
	var startProblem *api.Problem
	switch {
	case errors.Is(err, deploymentcheck.ErrCachePreflightPlanChanged):
		api.WriteProblem(w, cachePreflightPlanChanged())
	case errors.As(err, &startProblem) && api.CacheCandidateStartProblem(startProblem.Code) != nil:
		api.WriteProblem(w, startProblem)
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such production candidate")
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Candidate changed", "Select a ready production deployment that has no assigned traffic and check again."))
	default:
		api.WriteProblem(w, api.ErrCapacity("candidate cache check"))
	}
}

func preparedCachePromotionProblem(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "cache_prepared_promotion_blocked", "Cache preparation paused promotion", detail)
}

func (s *server) prepareCacheForTrafficChange(ctx context.Context, app state.App, deploymentID, version, attemptID, scheduleID string) (state.PreparedCacheFence, *api.Problem) {
	fence, problem := s.captureCacheForTrafficChange(ctx, app, deploymentID, version, attemptID, scheduleID)
	if problem != nil {
		return fence, problem
	}
	staging, ok := s.store.(cacheStagingProgressStore)
	if !ok {
		return state.PreparedCacheFence{}, preparedCachePromotionProblem("Gateway readiness is unavailable. Try again shortly.")
	}
	if problem := waitForCacheStaging(ctx, staging, app.ID, deploymentID, fence.StageID); problem != nil {
		return state.PreparedCacheFence{}, problem
	}
	return fence, nil
}

func (s *server) captureCacheForTrafficChange(ctx context.Context, app state.App, deploymentID, version, attemptID, scheduleID string) (state.PreparedCacheFence, *api.Problem) {
	var fence state.PreparedCacheFence
	target, problem := s.cachePreparationTarget(ctx, app, deploymentID, version)
	if problem != nil {
		return fence, problem
	}
	return s.capturePreparedCacheTarget(ctx, app, deploymentID, target, attemptID, scheduleID)
}

func (s *server) capturePreparedCacheTarget(ctx context.Context, app state.App, deploymentID string, target deploymentcheck.CachePreflightTarget, attemptID, scheduleID string) (state.PreparedCacheFence, *api.Problem) {
	var fence state.PreparedCacheFence
	stageID := uuid.NewString()
	target.PromotionOnly, target.StageID, target.AttemptID, target.ScheduleID = true, stageID, attemptID, scheduleID
	result, err := responsecheck.PrepareCachePreflight(ctx, s.gatewayControlURL(ctx), app.Slug, deploymentID, target)
	if err != nil {
		return fence, preparedCachePromotionProblem("The gateway could not prepare the responses. Confirm that the candidate is running and try again.")
	}
	for _, row := range result.Routes {
		if row.Result != api.CachePreflightEligible {
			return fence, preparedCachePromotionProblem(fmt.Sprintf("%s: %s", row.Path, cachePreparationRouteFailure(row.Reason)))
		}
	}
	if result.PreparedUntil == nil {
		return fence, preparedCachePromotionProblem("The selected responses expire too soon. Review the route freshness settings and try again.")
	}
	return state.PreparedCacheFence{StageID: stageID, PlanVersion: target.PlanVersion, ExpiresAt: *result.PreparedUntil}, nil
}

func (s *server) cachePreparationTarget(ctx context.Context, app state.App, deploymentID, version string) (deploymentcheck.CachePreflightTarget, *api.Problem) {
	return s.cachePreparationTargetForCanary(ctx, app, deploymentID, version, nil)
}

func (s *server) cachePreparationTargetForCanary(ctx context.Context, app state.App, deploymentID, version string, step *int) (deploymentcheck.CachePreflightTarget, *api.Problem) {
	var target deploymentcheck.CachePreflightTarget
	if _, err := deploymentcheck.CacheCandidateForPreparation(ctx, s.store, app, deploymentID, step); err != nil {
		if step != nil {
			return target, preparedCachePromotionProblem("The exact production candidate must still be at its final canary step.")
		}
		return target, preparedCachePromotionProblem("Cache preparation needs this production candidate to be ready with no assigned traffic.")
	}
	store, ok := optional.As[cacheDeployPlanSnapshotStore](s.store)
	if !ok {
		return target, preparedCachePromotionProblem("The cache preparation service is unavailable. Try again shortly.")
	}
	plan, routes, err := store.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		return target, preparedCachePromotionProblem("Gregale could not read the saved cache plan. Try again shortly.")
	}
	if !plan.Enabled || plan.Version != version || s.checkCachePreflightPlan(ctx, app, plan, routes) != nil {
		return target, preparedCachePromotionProblem("The saved cache plan changed. Review the selected routes and try again.")
	}
	target = deploymentcheck.CachePreflightTarget{AppID: app.ID, Host: plan.Host, PlanVersion: plan.Version, CanaryStep: step}
	for _, route := range routes {
		target.Routes = append(target.Routes, deploymentcheck.CachePreflightRoute{RuleID: route.RuleID, Path: route.Path})
	}
	return target, nil
}

func cachePreparationRouteFailure(reason string) string {
	switch reason {
	case "candidate_not_running":
		return "Start this candidate from the cache check, then try again."
	case "rule_changed":
		return "Review the saved cache rule and try again."
	case "unexpected_status":
		return "The GET request must return HTTP 200."
	case "response_too_large":
		return "The response exceeds the refresh size limit."
	case "incomplete_response":
		return "The candidate returned an incomplete GET response."
	case "sets_cookie":
		return "The response sets a cookie, which prevents shared caching."
	case "cache_control":
		return "The response uses a Cache-Control header that prevents shared caching."
	case "unsupported_vary":
		return "The response varies on a header outside the cache key."
	case "invalid_cache_tags":
		return "The response contains an invalid Cache-Tag header."
	default:
		return "The candidate response was unavailable. Try again shortly."
	}
}

type cacheStagingProgressStore interface {
	ReadCacheStagingProgress(context.Context, string, string, string, bool) (api.CacheStagingProgress, error)
}

func (s *server) getDeploymentCacheStaging(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, _, ok := s.cacheDeployApp(w, r, acct)
	if !ok {
		return
	}
	deployment, depErr := uuid.Parse(r.PathValue("deployment"))
	attempt, attemptErr := uuid.Parse(r.URL.Query().Get("attempt_id"))
	if depErr != nil || attemptErr != nil {
		api.WriteProblem(w, api.ErrValidation("supply a deployment and cache attempt UUID"))
		return
	}
	store, ok := s.store.(cacheStagingProgressStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("cache staging readiness"))
		return
	}
	progress, err := store.ReadCacheStagingProgress(r.Context(), app.ID, deployment.String(), attempt.String(), true)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("cache staging readiness"))
		return
	}
	if !progress.Prepared {
		progress = api.CacheStagingProgress{}
	}
	writeJSON(w, http.StatusOK, progress)
}

func waitForCacheStaging(parent context.Context, store cacheStagingProgressStore, app, deployment, stage string) *api.Problem {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		progress, err := store.ReadCacheStagingProgress(ctx, app, deployment, stage, false)
		if err != nil {
			return preparedCachePromotionProblem("Gregale could not confirm gateway readiness. Try again shortly.")
		}
		if !progress.Prepared {
			return preparedCachePromotionProblem("The cache preparation expired or changed while gateways were getting ready. Retry preparation.")
		}
		if progress.AllReady() {
			return nil
		}
		select {
		case <-ctx.Done():
			return preparedCachePromotionProblem(fmt.Sprintf(
				"%d of %d serving gateways confirmed readiness before the deadline. Retry preparation or use regular refresh.",
				progress.ReadyGateways, progress.ServingGateways))
		case <-tick.C:
		}
	}
}
