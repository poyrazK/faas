package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/rediscache"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// Managed Redis-compatible caches on Valkey (ADR-20261116192126).
//
// A cache is an internal app that runs api.ManagedValkeyImage on port 6379
// with at most one instance. The app gives it placement, scale to zero,
// billing and deletion; managed_valkey_caches marks it and holds its
// settings. Apps reach it at redis://<name>.svc.gregale:6379 through the
// private TCP service proxy.

func (s *server) registerRedisRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/redis", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.listRedisCaches))))
	mux.HandleFunc("POST /v1/redis", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.createRedisCache))))))
	mux.HandleFunc("GET /v1/redis/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.getRedisCache))))
	mux.HandleFunc("DELETE /v1/redis/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.deleteRedisCache))))
	mux.HandleFunc("PATCH /v1/redis/{name}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.updateRedisCache))))))
	mux.HandleFunc("POST /v1/redis/{name}/upgrade", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.idempotent(s.upgradeRedisCache))))))
	mux.HandleFunc("POST /v1/redis/{name}/restart", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.idempotent(s.restartRedisCache)))))
	mux.HandleFunc("POST /v1/redis/{name}/bindings", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.requireVerifiedEmail(s.bindRedisCache)))))
	// A read key may open a session: the proxy holds it to reads.
	mux.HandleFunc("POST /v1/redis/{name}/sessions", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.createRedisSession))))
	mux.HandleFunc("DELETE /v1/redis/{name}/sessions/{id}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeploymentReadSurface...)(s.cancelRedisSession))))
	mux.HandleFunc("DELETE /v1/redis/{name}/bindings/{app}", s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.unbindRedisCache))))
}

func (s *server) redisStore(w http.ResponseWriter) (state.ManagedValkeyStore, bool) {
	store, ok := s.store.(state.ManagedValkeyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("Redis-compatible caches are unavailable on this installation"))
		return nil, false
	}
	return store, true
}

func (s *server) listRedisCaches(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.redisStore(w)
	if !ok {
		return
	}
	caches, err := store.ListManagedValkeyCaches(r.Context(), acct.ID)
	if err != nil {
		s.refuseRedis(w, r, api.ErrCapacity("could not list Redis caches"), err, "account_id", acct.ID)
		return
	}
	out := api.ListRedisCachesResponse{Caches: []api.RedisCache{}, Limit: api.ManagedValkeyCachesFor(acct.Plan)}
	bindings := s.redisCacheBindings(r.Context(), acct)
	for _, cache := range caches {
		app, err := s.store.AppByID(r.Context(), cache.AppID)
		if err != nil {
			continue
		}
		response := redisCacheResponse(app, cache)
		response.Bindings = bindings[app.ID]
		out.Caches = append(out.Caches, response)
	}
	writeJSON(w, http.StatusOK, out)
}

// redisCacheBindings returns the account's cache bindings by cache app ID.
// A deploy reads them to remove the manifest bindings its gregale.yaml no
// longer declares (ADR-20261116192126 amendment 3).
func (s *server) redisCacheBindings(ctx context.Context, acct state.Account) map[string][]api.RedisCacheBindingInfo {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok {
		return nil
	}
	rows, err := grants.ListAccountManagedValkeyCacheGrants(ctx, acct.ID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: list managed cache bindings", "account_id", acct.ID, "err", err)
		return nil
	}
	out := map[string][]api.RedisCacheBindingInfo{}
	for _, row := range rows {
		out[row.CacheAppID] = append(out[row.CacheAppID], api.RedisCacheBindingInfo{App: row.AppSlug, EnvKey: row.EnvKey, Source: row.Source, Environment: api.RedisBindingEnvironment(row.Scope)})
	}
	return out
}

func (s *server) getRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, cache, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	response := redisCacheResponse(app, cache)
	// `gregale redis cli` runs through a bound app; it picks the only one.
	if grants, ok := s.store.(state.ManagedValkeyGrantStore); ok {
		rows, err := grants.ListManagedValkeyCacheGrants(r.Context(), app.ID)
		if err != nil {
			s.log.WarnContext(r.Context(), "apid: list managed cache bindings", "cache_app_id", app.ID, "err", err)
		}
		for _, row := range rows {
			response.BoundApps = append(response.BoundApps, row.AppSlug)
			response.Bindings = append(response.Bindings, api.RedisCacheBindingInfo{App: row.AppSlug, EnvKey: row.EnvKey, Source: row.Source, Environment: api.RedisBindingEnvironment(row.Scope)})
		}
	}
	response.Usage = s.redisCacheUsage(r.Context(), app.ID)
	response.State = s.redisCacheState(r.Context(), app)
	writeJSON(w, http.StatusOK, response)
}

// Cache states `gregale redis get` shows.
const (
	redisCacheStateRunning  = "running"
	redisCacheStateStarting = "starting"
	redisCacheStateParked   = "parked"
)

// redisCacheState reads whether the cache's VM is running, starting or
// parked from its latest instances. A failed read answers empty, and the
// CLI falls back to the app status.
func (s *server) redisCacheState(ctx context.Context, app state.App) string {
	instances, err := s.store.ListLatestInstancesForApp(ctx, app.ID, api.DefaultInstanceHistoryLimit)
	if err != nil {
		s.log.WarnContext(ctx, "apid: redis get: read instances", "app_id", app.ID, "err", err)
		return ""
	}
	out := redisCacheStateParked
	for _, instance := range instances {
		switch state.State(instance.State) {
		case state.StateRunning:
			return redisCacheStateRunning
		case state.StateWaking, state.StateColdBooting:
			out = redisCacheStateStarting
		}
	}
	return out
}

// redisCacheUsage is the cache's latest usage sample, or nil when there is
// none yet or the store keeps none.
func (s *server) redisCacheUsage(ctx context.Context, appID string) *api.RedisCacheUsage {
	stats, ok := s.store.(state.ManagedValkeyStatsStore)
	if !ok {
		return nil
	}
	sample, err := stats.LatestManagedValkeyCacheSample(ctx, appID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			s.log.WarnContext(ctx, "apid: read managed cache usage", "cache_app_id", appID, "err", err)
		}
		return nil
	}
	return rediscache.Usage(sample)
}

// loadRedisCache resolves {name} to the caller's cache app.
func (s *server) loadRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.ManagedValkeyCache, bool) {
	store, ok := s.redisStore(w)
	if !ok {
		return state.App{}, state.ManagedValkeyCache{}, false
	}
	// A name nothing holds is a missing cache, not a missing app: get and
	// unbind of a typo answered "no such app" (prod hunt 2026-11-28).
	if _, err := s.store.AppBySlug(r.Context(), r.PathValue("name")); errors.Is(err, state.ErrNotFound) {
		s.refuseRedis(w, r, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Redis cache not found",
			"no Redis cache named "+r.PathValue("name")).WithHint("gregale redis list names your caches."), nil)
		return state.App{}, state.ManagedValkeyCache{}, false
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("name"))
	if !ok {
		return state.App{}, state.ManagedValkeyCache{}, false
	}
	cache, err := store.GetManagedValkeyCache(r.Context(), app.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.refuseRedis(w, r, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found",
			"no Redis cache named "+app.Slug+"; it is an app, not a cache"), nil, "app_id", app.ID)
		return state.App{}, state.ManagedValkeyCache{}, false
	case err != nil:
		s.refuseRedis(w, r, api.ErrCapacity("could not load Redis cache"), err, "app_id", app.ID)
		return state.App{}, state.ManagedValkeyCache{}, false
	}
	return app, cache, true
}

func (s *server) createRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateRedisCacheRequest
	if err := decodeJSON(r, &req); err != nil {
		s.refuseRedis(w, r, api.ErrValidation(err.Error()), nil, "account_id", acct.ID)
		return
	}
	app, cache, problem := s.provisionRedisCache(r, acct, req)
	if problem != nil {
		s.refuseRedis(w, r, problem, nil, "account_id", acct.ID, "name", req.Name)
		return
	}
	writeJSON(w, http.StatusCreated, redisCacheResponse(app, cache))
}

// redisCacheDefaults fills a create request's omitted settings.
func redisCacheDefaults(plan api.Plan, req api.CreateRedisCacheRequest) api.CreateRedisCacheRequest {
	if req.MemoryMB == 0 {
		req.MemoryMB = min(api.ManagedValkeyDefaultMemoryMB, max(api.ManagedValkeyMaxMemoryFor(plan), api.ManagedValkeyMinMemoryMB))
	}
	if req.EvictionPolicy == "" {
		req.EvictionPolicy = api.ManagedValkeyDefaultEvictionPolicy
	}
	if req.IdleTimeoutS == 0 {
		req.IdleTimeoutS = api.ManagedValkeyDefaultIdleTimeoutS
	}
	return req
}

// redisCacheAdmission checks a create request against the plan.
func (s *server) redisCacheAdmission(r *http.Request, store state.ManagedValkeyStore, acct state.Account, req api.CreateRedisCacheRequest) *api.Problem {
	limit := api.ManagedValkeyCachesFor(acct.Plan)
	if limit == 0 {
		return api.ErrManagedValkeyNotInPlan(acct.Plan)
	}
	for _, problem := range []*api.Problem{
		api.ValidateManagedValkeyMemory(acct.Plan, req.MemoryMB),
		api.ValidateManagedValkeyEvictionPolicy(req.EvictionPolicy),
		api.ValidateManagedValkeyIdleTimeout(req.IdleTimeoutS),
	} {
		if problem != nil {
			return problem
		}
	}
	existing, err := store.ListManagedValkeyCaches(r.Context(), acct.ID)
	if err != nil {
		return api.ErrCapacity("could not count Redis caches")
	}
	if len(existing) >= limit {
		return api.ErrManagedValkeyLimit(acct.Plan, limit)
	}
	return nil
}

// provisionRedisCache creates a cache: its internal app, the marker row and
// the Valkey deployment. The HTTP handler and Compose provisioning share it.
func (s *server) provisionRedisCache(r *http.Request, acct state.Account, req api.CreateRedisCacheRequest) (state.App, state.ManagedValkeyCache, *api.Problem) {
	store, ok := s.store.(state.ManagedValkeyStore)
	if !ok {
		return state.App{}, state.ManagedValkeyCache{}, api.ErrCapacity("Redis-compatible caches are unavailable on this installation")
	}
	if !s.privateServiceTCPEnabled() {
		return state.App{}, state.ManagedValkeyCache{}, errPrivateServiceTCPOff()
	}
	req = redisCacheDefaults(acct.Plan, req)
	created, cache, problem := s.admitRedisCache(r, store, acct, req)
	if problem != nil {
		return state.App{}, state.ManagedValkeyCache{}, problem
	}
	s.emitAppCreated(r.Context(), created)
	if problem := s.deployRedisCache(r, acct, created, req); problem != nil {
		return state.App{}, state.ManagedValkeyCache{}, problem
	}
	s.audit.Emit(r.Context(), "redis.created", &acct.ID, map[string]any{
		"app_id": created.ID, "name": created.Slug, "memory_mb": cache.MemoryMB, "eviction_policy": cache.EvictionPolicy,
	})
	return created, cache, nil
}

// redisNameTaken refuses a cache name another app or cache holds. A name
// the caller's own deleted app or cache still holds names the purge that
// frees it; the refusal gave no way forward (prod hunt 2026-11-28).
func (s *server) redisNameTaken(ctx context.Context, acct state.Account, name string) *api.Problem {
	problem := api.NewProblem(http.StatusConflict, api.CodeValidation, "Name taken",
		"the name "+name+" is already in use by an app or cache")
	if app, err := s.store.AppBySlugIncludingDeleted(ctx, name); err == nil && app.AccountID == acct.ID &&
		(app.Status == state.AppDeleted || app.DeletedAt != nil) {
		return problem.WithHint(fmt.Sprintf("Your deleted app or cache %s still holds the name. Run gregale app purge %s to free it, or pick another name.", name, name))
	}
	return problem.WithHint("Pick another name; gregale redis list and gregale apps list show the names you use.")
}

// admitRedisCache checks the plan and records the cache's app and marker
// under the account's cache lock, so concurrent creates count each other
// (prod hunt 2026-11-28: nine at once left an account at 12 of 10).
func (s *server) admitRedisCache(r *http.Request, store state.ManagedValkeyStore, acct state.Account, req api.CreateRedisCacheRequest) (state.App, state.ManagedValkeyCache, *api.Problem) {
	if locker, ok := s.store.(state.ManagedValkeyLocker); ok {
		release, err := locker.AcquireManagedValkeyLock(r.Context(), state.ManagedValkeyAccountLockKey(acct.ID))
		if err != nil {
			s.log.WarnContext(r.Context(), "apid: redis cache admission lock", "account_id", acct.ID, "err", err)
			return state.App{}, state.ManagedValkeyCache{}, api.ErrCapacity("could not lock the account's Redis caches; retry")
		}
		defer release(context.WithoutCancel(r.Context()))
	}
	if problem := s.redisCacheAdmission(r, store, acct, req); problem != nil {
		return state.App{}, state.ManagedValkeyCache{}, problem
	}
	created, problem := s.createRedisCacheApp(r, acct, req)
	if problem != nil {
		return state.App{}, state.ManagedValkeyCache{}, problem
	}
	cache, err := store.CreateManagedValkeyCache(r.Context(), state.ManagedValkeyCache{
		AppID: created.ID, AccountID: acct.ID, MemoryMB: req.MemoryMB, EvictionPolicy: req.EvictionPolicy,
	})
	if err != nil {
		return state.App{}, state.ManagedValkeyCache{}, api.ErrCapacity("could not record Redis cache")
	}
	return created, cache, nil
}

// createRedisCacheApp creates the cache's internal app: port 6379, at most
// one instance (two would be two different caches), scale to zero.
func (s *server) createRedisCacheApp(r *http.Request, acct state.Account, req api.CreateRedisCacheRequest) (state.App, *api.Problem) {
	// buildApp words these as app slugs; a cache has a name (prod hunt
	// 2026-12-05).
	if api.IsReservedAppSlug(req.Name) {
		return state.App{}, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Reserved cache name", fmt.Sprintf("cache name %q is reserved for a Gregale service", req.Name))
	}
	if !validSlug(req.Name) {
		return state.App{}, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid cache name", "cache name must be 3–40 chars, lowercase letters, digits, and hyphens")
	}
	limits := api.MustLimitsFor(acct.Plan)
	app, problem := s.buildApp(acct, api.CreateAppRequest{
		Slug:       req.Name,
		Visibility: string(api.AppVisibilityInternal),
		RAMMB:      api.ManagedValkeyVMRAMMB(req.MemoryMB),
	}, limits)
	if problem != nil {
		return state.App{}, problem
	}
	// Plan idle timeouts for apps do not apply to a cache
	// (ADR-20261116192126); schedd's reaper applies the cache bounds too.
	app.IdleTimeoutS = api.ManagedValkeyEffectiveIdleTimeoutS(req.IdleTimeoutS)
	app.MaxConcurrency = 1
	app.MinInstances = 0
	app.Manifest.Port = api.ManagedValkeyPort
	// The handoff opens port 6379 only after replication catches up, so
	// a resize or upgrade gets the plan's whole startup window.
	app.Manifest.StartupDeadlineS = limits.MaxStartupDeadlineS
	app.Manifest.Ports = []api.WorkloadPort{{Name: "redis", Port: api.ManagedValkeyPort, Protocol: api.WorkloadPortTCP, Internal: true}}
	app.NodeID = ""
	// A cache counts against the plan's caches, not its apps
	// (ADR-20261116192126 amendment 4).
	app.ManagedCache = true
	created, err := s.createAppIfUnderQuotaWithActivity(r.Context(), r, acct, app, limits)
	var qe *state.QuotaError
	switch {
	case errors.As(err, &qe):
		return state.App{}, api.ErrManagedValkeyLimit(acct.Plan, api.ManagedValkeyCachesFor(acct.Plan)).
			WithLimit(int64(qe.Limit), int64(qe.Observed+1))
	case errors.Is(err, state.ErrConflict):
		return state.App{}, s.redisNameTaken(r.Context(), acct, req.Name)
	case err != nil:
		return state.App{}, api.ErrCapacity("could not create Redis cache")
	}
	if _, err := s.store.UpdateApp(r.Context(), created.ID, state.UpdateAppParams{
		ScalingPolicy: &state.ScalingPolicy{MinInstances: 0, MaxInstances: 1}, SetScalingPolicy: true,
	}); err != nil {
		s.log.Warn("apid: redis cache scaling policy", "app_id", created.ID, "err", err)
		return state.App{}, api.ErrCapacity("could not configure Redis cache")
	}
	return created, nil
}

// deployRedisCache deploys the pinned Valkey image through the ordinary image
// path, so every deploy gate applies.
func (s *server) deployRedisCache(r *http.Request, acct state.Account, app state.App, req api.CreateRedisCacheRequest) *api.Problem {
	rec := httptest.NewRecorder()
	s.createImageDeployment(rec, r, acct, app, api.MustLimitsFor(acct.Plan), api.CreateDeploymentRequest{
		Image: api.ManagedValkeyImage,
		Overrides: &api.CreateDeploymentOverrides{
			Entrypoint: api.ManagedValkeyServerCommand(req.MemoryMB, req.EvictionPolicy),
			Port:       api.ManagedValkeyPort,
		},
	}, false)
	if rec.Code == http.StatusAccepted {
		return nil
	}
	s.log.Warn("apid: redis cache deploy refused", "app_id", app.ID, "status", rec.Code)
	var problem api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || problem.Code == "" {
		return api.ErrCapacity("could not deploy Redis cache")
	}
	problem.Status = rec.Code
	return &problem
}

func (s *server) deleteRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	if problem := s.redisCacheStillBound(r.Context(), app); problem != nil {
		s.refuseRedisChange(w, r, app, problem, nil)
		return
	}
	// The ordinary app delete tears down the VM and its snapshots; the
	// marker row goes with the app (ON DELETE CASCADE at purge).
	r.SetPathValue("slug", app.Slug)
	recorder := &statusRecorder{ResponseWriter: w}
	s.deleteApp(recorder, r, acct)
	if recorder.status >= 200 && recorder.status < 300 {
		s.dropDeletedAppBindings(context.WithoutCancel(r.Context()), acct, app)
	}
}

// dropDeletedAppBindings removes the cache's bindings held by soft-deleted
// apps, and the URL each one set, once the cache is deleted. A deleted app
// does not block the delete, but restoring it brought back a URL to a deleted
// cache with no warning (prod hunt 2026-12-05). It runs only after the delete
// succeeded, so a refused delete keeps them. Failures are logged: the proxy
// refuses the dangling URL.
func (s *server) dropDeletedAppBindings(ctx context.Context, acct state.Account, cacheApp state.App) {
	reader, ok := s.store.(state.ManagedValkeyDeletedGrantsReader)
	grants, isGrantStore := s.store.(state.ManagedValkeyGrantStore)
	if !ok || !isGrantStore {
		return
	}
	held, err := reader.ListManagedValkeyCacheGrantsOfDeletedApps(ctx, cacheApp.ID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: redis delete: list deleted apps' bindings", "cache_app_id", cacheApp.ID, "err", err)
		return
	}
	for _, grant := range held {
		if grant.EnvKey != "" {
			s.dropCacheVariable(ctx, acct, state.App{ID: grant.AppID}, state.ManagedValkeyGrantScope(grant.Scope), grant.EnvKey, cacheApp.Slug)
		}
		if _, err := grants.RevokeManagedValkeyCacheGrant(ctx, cacheApp.ID, grant.AppID); err != nil && !errors.Is(err, state.ErrNotFound) {
			s.log.WarnContext(ctx, "apid: redis delete: drop deleted app's binding", "cache_app_id", cacheApp.ID, "app_id", grant.AppID, "err", err)
		}
	}
}

// redisCacheStillBound refuses to delete a cache live apps are bound to.
// Deleting it left each app's connection variable pointing at a cache that
// answers every command "ERR cache unavailable, retry the command" (prod
// hunt r50); managed Postgres refuses the same way while apps are attached.
func (s *server) redisCacheStillBound(ctx context.Context, cacheApp state.App) *api.Problem {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok {
		return nil
	}
	bound, err := grants.ListManagedValkeyCacheGrantees(ctx, cacheApp.ID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: list managed cache bindings", "cache_app_id", cacheApp.ID, "err", err)
		return api.ErrCapacity("could not check the cache's bindings; retry the delete")
	}
	if len(bound) == 0 {
		return nil
	}
	steps := make([]string, 0, len(bound))
	for _, app := range bound {
		steps = append(steps, fmt.Sprintf("gregale redis unbind %s --app %s", cacheApp.Slug, app))
	}
	return api.NewProblem(http.StatusConflict, "redis_cache_bound", "Cache is still bound",
		fmt.Sprintf("%s is bound to %s; deleting it would leave their connection variable pointing at a deleted cache",
			cacheApp.Slug, strings.Join(bound, ", "))).
		WithHint("Unbind each app (" + strings.Join(steps, "; ") + "), unset its connection variable with gregale env unset, then delete the cache.")
}

// updateRedisCache resizes a cache or changes its eviction policy through the
// replication handoff (ADR-20261116192126 slice 4): the new VM copies the
// running cache before it serves, so no data is lost.
func (s *server) updateRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	var req api.UpdateRedisCacheRequest
	if err := decodeJSON(r, &req); err != nil {
		s.refuseRedisChange(w, r, app, api.ErrValidation(err.Error()), nil)
		return
	}
	nothing := api.ErrValidation("nothing to change: give memory_mb, eviction_policy or idle_timeout_s")
	if req.MemoryMB == 0 && req.EvictionPolicy == "" && req.IdleTimeoutS == 0 {
		s.refuseRedisChange(w, r, app, nothing, nil)
		return
	}
	release, cache, ok := s.beginRedisCacheChange(w, r, app)
	if !ok {
		return
	}
	defer release(context.WithoutCancel(r.Context()))
	next := cache
	if req.MemoryMB != 0 {
		next.MemoryMB = req.MemoryMB
	}
	if req.EvictionPolicy != "" {
		next.EvictionPolicy = req.EvictionPolicy
	}
	handoff := next.MemoryMB != cache.MemoryMB || next.EvictionPolicy != cache.EvictionPolicy
	if !handoff && req.IdleTimeoutS == 0 {
		s.refuseRedisChange(w, r, app, nothing, nil)
		return
	}
	// The size is checked only when it changes: a cache created under an
	// earlier, larger plan maximum still takes idle-timeout changes, and
	// handOffRedisCache refuses a VM that no longer fits.
	var memoryProblem *api.Problem
	if req.MemoryMB != 0 {
		memoryProblem = api.ValidateManagedValkeyMemory(acct.Plan, next.MemoryMB)
	}
	if problem := firstProblem(memoryProblem, api.ValidateManagedValkeyEvictionPolicy(next.EvictionPolicy),
		api.ValidateManagedValkeyIdleTimeout(req.IdleTimeoutS)); problem != nil {
		s.refuseRedisChange(w, r, app, problem, nil)
		return
	}
	if next.MemoryMB < cache.MemoryMB && !req.Evict {
		s.refuseRedisChange(w, r, app, errRedisShrinkNeedsEvict(app.Slug, cache, next), nil)
		return
	}
	// Only a change that starts a VM waits for an earlier one; an idle
	// timeout alone changes no VM.
	if handoff {
		if problem := s.redisChangeInFlight(r.Context(), app); problem != nil {
			s.refuseRedisChange(w, r, app, problem, nil)
			return
		}
	}
	previousIdle := app.IdleTimeoutS
	if app, ok = s.setRedisIdleTimeout(w, r, app, req.IdleTimeoutS); !ok {
		return
	}
	if !handoff {
		writeJSON(w, http.StatusOK, api.RedisCacheChange{Cache: redisCacheResponse(app, cache)})
		return
	}
	if !s.handOffRedisCache(w, r, acct, app, next) && previousIdle != app.IdleTimeoutS {
		// The change was refused: the cache keeps its old idle timeout too.
		if _, err := s.store.UpdateApp(context.WithoutCancel(r.Context()), app.ID, state.UpdateAppParams{IdleTimeoutS: &previousIdle, SetIdleTimeout: true}); err != nil {
			s.log.Warn("apid: redis cache change rollback", "app_id", app.ID, "err", err)
		}
	}
}

// errRedisCacheOutgrewPlan refuses a handoff of a cache whose VM no longer
// fits the plan: caches created before the VM reserved fragmentation room
// (ADR-20261116192126 amendment 1) can be larger than the plan's maximum.
func errRedisCacheOutgrewPlan(name string, plan api.Plan, memoryMB int) *api.Problem {
	maxMB := api.ManagedValkeyMaxMemoryFor(plan)
	return api.NewProblem(http.StatusConflict, "redis_cache_exceeds_plan", "Redis cache is larger than the plan allows",
		fmt.Sprintf("%s holds %d MB; the largest cache on the %s plan is now %d MB, because the cache's VM reserves room for memory fragmentation", name, memoryMB, plan, maxMB)).
		WithLimit(int64(maxMB), int64(memoryMB)).
		WithHint(fmt.Sprintf("Shrink it first with gregale redis resize %s --memory %d --evict, or upgrade the plan.", name, maxMB))
}

// setRedisIdleTimeout records a new idle timeout on the cache's app. It
// takes effect at the reaper's next tick; the running VM is untouched.
func (s *server) setRedisIdleTimeout(w http.ResponseWriter, r *http.Request, app state.App, seconds int) (state.App, bool) {
	if seconds == 0 || seconds == app.IdleTimeoutS {
		return app, true
	}
	updated, err := s.store.UpdateApp(r.Context(), app.ID, state.UpdateAppParams{IdleTimeoutS: &seconds, SetIdleTimeout: true})
	if err != nil {
		s.refuseRedisChange(w, r, app, api.ErrCapacity("could not change the cache's idle timeout"), err)
		return app, false
	}
	return updated, true
}

// errRedisShrinkNeedsEvict refuses a shrink the caller did not allow to evict
// keys, and names the flag that allows it.
func errRedisShrinkNeedsEvict(name string, cache, next state.ManagedValkeyCache) *api.Problem {
	command := fmt.Sprintf("gregale redis resize %s --memory %d", name, next.MemoryMB)
	if next.EvictionPolicy != cache.EvictionPolicy {
		command += " --eviction-policy " + next.EvictionPolicy
	}
	return api.NewProblem(http.StatusConflict, "cache_shrink_needs_evict", "Shrinking needs --evict",
		fmt.Sprintf("%s holds up to %d MB and would shrink to %d MB, which may not fit its data; set evict to let the cache drop keys by its eviction policy", name, cache.MemoryMB, next.MemoryMB)).
		WithHint("Run " + command + " --evict.")
}

// refuseRedisChange writes a refused request about an existing cache and logs
// it by the cache's app ID.
func (s *server) refuseRedisChange(w http.ResponseWriter, r *http.Request, app state.App, problem *api.Problem, cause error) {
	s.refuseRedis(w, r, problem, cause, "app_id", app.ID)
}

// refuseRedis writes a refused Redis request and logs it with the request's
// context, so a refusal a customer reports can be found (a resize refusal in
// the 2026-11-24 trial left no trace). attrs name the cache or account; cause
// is the error behind a server-side refusal, or nil. A 5xx refusal logs at
// Warn so it surfaces next to other failures.
func (s *server) refuseRedis(w http.ResponseWriter, r *http.Request, problem *api.Problem, cause error, attrs ...any) {
	attrs = append(attrs, "route", r.Pattern, "status", problem.Status, "code", problem.Code, "detail", problem.Detail)
	if cause != nil {
		attrs = append(attrs, "err", cause)
	}
	if problem.Status >= http.StatusInternalServerError {
		s.log.WarnContext(r.Context(), "apid: redis request refused", attrs...)
	} else {
		s.log.InfoContext(r.Context(), "apid: redis request refused", attrs...)
	}
	api.WriteProblem(w, problem)
}

// upgradeRedisCache moves a cache to the current Valkey image through the
// same handoff, keeping its size, policy and data.
func (s *server) upgradeRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	release, cache, ok := s.beginRedisCacheChange(w, r, app)
	if !ok {
		return
	}
	defer release(context.WithoutCancel(r.Context()))
	if problem := s.redisChangeInFlight(r.Context(), app); problem != nil {
		s.refuseRedisChange(w, r, app, problem, nil)
		return
	}
	// A cache already on the current release needs no new VM; a handoff
	// would only close every open connection (prod hunt 2026-12-05). One
	// that outgrew its plan still goes to the handoff, which refuses it.
	fits := api.ManagedValkeyVMRAMMB(cache.MemoryMB) <= api.MustLimitsFor(acct.Plan).RAMMB
	if fits && s.redisRunsCurrentImage(r.Context(), app) {
		writeJSON(w, http.StatusOK, api.RedisCacheChange{Cache: redisCacheResponse(app, cache), UpToDate: true})
		return
	}
	s.handOffRedisCache(w, r, acct, app, cache)
}

// redisRunsCurrentImage reports whether every live deployment of the cache
// runs ManagedValkeyImage. A failed read answers false, so the update runs.
func (s *server) redisRunsCurrentImage(ctx context.Context, app state.App) bool {
	live, err := s.store.LiveDeployments(ctx, app.ID)
	if err != nil || len(live) == 0 {
		return false
	}
	for _, dep := range live {
		if dep.ImageDigest != api.ManagedValkeyImage {
			return false
		}
	}
	return true
}

// beginRedisCacheChange takes the cache's change lock and re-reads the
// settings under it. A change that starts a VM also checks
// redisChangeInFlight under the lock. Two concurrent resizes on prod (hunt 2026-11-28)
// both started a handoff: the record kept one size and the VM that went live
// ran the other's maxmemory.
func (s *server) beginRedisCacheChange(w http.ResponseWriter, r *http.Request, app state.App) (func(context.Context), state.ManagedValkeyCache, bool) {
	store, ok := s.redisStore(w)
	if !ok {
		return nil, state.ManagedValkeyCache{}, false
	}
	release := func(context.Context) {}
	if locker, ok := s.store.(state.ManagedValkeyLocker); ok {
		var err error
		if release, err = locker.AcquireManagedValkeyLock(r.Context(), state.ManagedValkeyCacheLockKey(app.ID)); err != nil {
			s.refuseRedisChange(w, r, app, api.ErrCapacity("could not lock the Redis cache for the change; retry"), err)
			return nil, state.ManagedValkeyCache{}, false
		}
	}
	cache, err := store.GetManagedValkeyCache(r.Context(), app.ID)
	if err != nil {
		release(context.WithoutCancel(r.Context()))
		s.refuseRedisChange(w, r, app, api.ErrCapacity("could not load Redis cache"), err)
		return nil, state.ManagedValkeyCache{}, false
	}
	return release, cache, true
}

// redisChangeInFlight refuses a change while the cache's latest deployment
// is still coming up. One older than the handoff window no longer copies
// the cache and does not block.
func (s *server) redisChangeInFlight(ctx context.Context, app state.App) *api.Problem {
	dep, err := s.store.LatestDeployment(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		s.log.WarnContext(ctx, "apid: redis change: read latest deployment", "app_id", app.ID, "err", err)
		return api.ErrCapacity("could not check the cache's earlier changes; retry")
	}
	switch dep.Status {
	case state.DeployPending, state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting:
	default:
		return nil
	}
	if !dep.CreatedAt.IsZero() && timeNow().Sub(dep.CreatedAt) > api.ManagedValkeyHandoffWindowS*time.Second {
		return nil
	}
	return api.NewProblem(http.StatusConflict, "redis_change_in_progress", "Redis cache change in progress",
		fmt.Sprintf("%s is still starting the VM of an earlier create, resize or update", app.Slug)).
		WithHint(fmt.Sprintf("Wait until gregale redis get %s shows it active, then retry.", app.Slug))
}

// handOffRedisCache records the cache's next settings and deploys a VM that
// copies the running cache before it serves. It reports whether the change
// started; a refusal has been written to w.
func (s *server) handOffRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, next state.ManagedValkeyCache) bool {
	store, ok := s.redisStore(w)
	if !ok {
		return false
	}
	if api.ManagedValkeyVMRAMMB(next.MemoryMB) > api.MustLimitsFor(acct.Plan).RAMMB {
		s.refuseRedisChange(w, r, app, errRedisCacheOutgrewPlan(app.Slug, acct.Plan, next.MemoryMB), nil)
		return false
	}
	previous, err := store.GetManagedValkeyCache(r.Context(), app.ID)
	if err != nil {
		s.refuseRedisChange(w, r, app, api.ErrCapacity("could not load Redis cache"), err)
		return false
	}
	previousRAM := app.RAMMB
	rollback := func(ctx context.Context) {
		if _, err := s.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{RAMMB: &previousRAM}); err != nil {
			s.log.Warn("apid: redis cache change rollback", "app_id", app.ID, "err", err)
		}
		if _, err := store.UpdateManagedValkeyCache(ctx, app.ID, previous.MemoryMB, previous.EvictionPolicy); err != nil {
			s.log.Warn("apid: redis cache change rollback", "app_id", app.ID, "err", err)
		}
	}
	// The handoff copies from the running VM. A parked cache's snapshot has
	// the old RAM shape and cannot restore once the app's RAM changes, so it
	// would cold-boot empty and the copy would be empty (native run
	// redis-20261118T095202). Wake it first, while the RAM still matches.
	if problem := s.redisEnsureRunning(r.Context(), acct, app); problem != nil {
		s.refuseRedisChange(w, r, app, problem, nil)
		return false
	}
	ram := api.ManagedValkeyVMRAMMB(next.MemoryMB)
	if ram != app.RAMMB {
		updated, err := s.store.UpdateApp(r.Context(), app.ID, state.UpdateAppParams{RAMMB: &ram})
		if err != nil {
			s.refuseRedisChange(w, r, app, api.ErrCapacity("could not resize Redis cache"), err)
			return false
		}
		app = updated
	}
	cache, err := store.UpdateManagedValkeyCache(r.Context(), app.ID, next.MemoryMB, next.EvictionPolicy)
	if err != nil {
		rollback(r.Context())
		s.refuseRedisChange(w, r, app, api.ErrCapacity("could not record Redis cache change"), err)
		return false
	}
	until := timeNow().Unix() + api.ManagedValkeyHandoffWindowS
	rec := httptest.NewRecorder()
	s.createImageDeployment(rec, r, acct, app, api.MustLimitsFor(acct.Plan), api.CreateDeploymentRequest{
		Image: api.ManagedValkeyImage,
		Overrides: &api.CreateDeploymentOverrides{
			Entrypoint: api.ManagedValkeyHandoffCommand(s.redisHandoffSource(r.Context(), app), cache.MemoryMB, cache.EvictionPolicy, until),
			Port:       api.ManagedValkeyPort,
		},
	}, false)
	if rec.Code != http.StatusAccepted {
		// The running VM keeps serving with its old settings.
		rollback(r.Context())
		var problem api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || problem.Code == "" {
			s.refuseRedisChange(w, r, app, api.ErrCapacity("could not deploy the Redis cache change"), err)
			return false
		}
		problem.Status = rec.Code
		s.refuseRedisChange(w, r, app, &problem, nil)
		return false
	}
	var dep api.DeploymentResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &dep)
	s.audit.Emit(r.Context(), "redis.handoff_started", &acct.ID, map[string]any{
		"app_id": app.ID, "name": app.Slug, "memory_mb": cache.MemoryMB, "eviction_policy": cache.EvictionPolicy, "deployment_id": dep.ID,
	})
	writeJSON(w, http.StatusAccepted, api.RedisCacheChange{Cache: redisCacheResponse(app, cache), DeploymentID: dep.ID})
	return true
}

func firstProblem(problems ...*api.Problem) *api.Problem {
	for _, problem := range problems {
		if problem != nil {
			return problem
		}
	}
	return nil
}

// restartRedisCache restarts a cache's VM and keeps its data: schedd's normal
// restart snapshots the running instance and wakes from that snapshot. A
// fresh restart, which discards snapshots, is never used for a cache.
func (s *server) restartRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	if app.Status != state.AppActive {
		s.refuseRedisChange(w, r, app, redisRestartRefusal(app), nil)
		return
	}
	// A restart during a resize or update would restart the VM the handoff
	// is copying from (prod hunt 2026-12-05).
	if problem := s.redisChangeInFlight(r.Context(), app); problem != nil {
		s.refuseRedisChange(w, r, app, problem, nil)
		return
	}
	query := r.URL.Query()
	query.Del("fresh")
	r.URL.RawQuery = query.Encode()
	r.SetPathValue("slug", app.Slug)
	s.restartApp(w, r, acct)
}

// redisRestartRefusal explains a restart of a cache that is not running. A
// parked cache wakes with its data on its next connection; one between VMs
// during a resize or update shows as parked too until the new VM serves.
// Neither names the backing app, which customers never see.
func redisRestartRefusal(app state.App) *api.Problem {
	if app.Status == state.AppEvictedCold {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Redis cache is not running",
			fmt.Sprintf("%s is parked or switching to a new VM after a resize or update, so nothing is running to restart; its next connection starts it with its data", app.Slug)).
			WithHint(fmt.Sprintf("No restart is needed. Check its state with gregale redis get %s.", app.Slug))
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Redis cache is not active",
		fmt.Sprintf("%s is %s; only an active cache can be restarted", app.Slug, app.Status))
}

func (s *server) bindRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	cacheApp, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	var req api.BindRedisCacheRequest
	if err := decodeJSON(r, &req); err != nil {
		s.refuseRedisChange(w, r, cacheApp, api.ErrValidation(err.Error()), nil)
		return
	}
	if req.EnvKey == "" {
		req.EnvKey = api.ManagedValkeyDefaultBindingEnv
	}
	if req.App == "" {
		s.refuseRedisChange(w, r, cacheApp, api.ErrValidation("app is required"), nil)
		return
	}
	if p := firstProblem(api.ValidateManagedValkeyBindingEnvKey(req.EnvKey), validateRedisBindingSource(req.Source)); p != nil {
		s.refuseRedisChange(w, r, cacheApp, p, nil)
		return
	}
	target, ok := s.loadApp(w, r, acct, req.App)
	if !ok {
		return
	}
	scope, problem := s.redisBindingScope(r.Context(), acct, target, req.Environment)
	if problem != nil {
		s.refuseRedisChange(w, r, cacheApp, problem, nil)
		return
	}
	if problem := s.redisBindTargetProblem(r.Context(), acct, cacheApp, target, req, scope); problem != nil {
		s.refuseRedisChange(w, r, cacheApp, problem, nil)
		return
	}
	if problem := s.redisBoundInOtherEnvironment(r.Context(), cacheApp, target, scope); problem != nil {
		s.refuseRedisChange(w, r, cacheApp, problem, nil)
		return
	}
	// The variable first: a grant recorded for a bind that then failed
	// would claim a variable and source the app never got.
	limits := api.MustLimitsFor(acct.Plan)
	if problem := s.sealAndPersistRecorded(r, acct, target, scope, req.EnvKey,
		api.ManagedValkeyURL(cacheApp.Slug), api.SecretClassPersistent, limits); problem != nil {
		s.refuseRedisChange(w, r, cacheApp, problem, nil)
		return
	}
	if problem := s.grantRedisCache(r.Context(), acct, cacheApp, target, req.EnvKey, req.Source, scope); problem != nil {
		s.refuseRedisChange(w, r, cacheApp, problem, nil)
		return
	}
	s.audit.Emit(r.Context(), "redis.bound", &acct.ID, map[string]any{
		"cache_app_id": cacheApp.ID, "app_id": target.ID, "env_key": req.EnvKey, "source": req.Source, "scope": scope,
	})
	writeJSON(w, http.StatusOK, api.RedisCacheBinding{Cache: cacheApp.Slug, App: target.Slug, EnvKey: req.EnvKey,
		Environment: api.RedisBindingEnvironment(scope)})
}

// validateRedisBindingSource accepts a hand binding or a gregale.yaml one;
// Compose bindings are made by Compose provisioning only.
func validateRedisBindingSource(source string) *api.Problem {
	switch source {
	case "", api.RedisBindingSourceCLI, api.RedisBindingSourceManifest:
		return nil
	}
	return api.ErrValidation(fmt.Sprintf("source must be %s or %s", api.RedisBindingSourceCLI, api.RedisBindingSourceManifest))
}

// redisBindTargetProblem checks the app a cache is being bound to: not the
// cache itself, not another cache, and no variable of the binding's name
// that the bind would replace.
func (s *server) redisBindTargetProblem(ctx context.Context, acct state.Account, cacheApp, target state.App, req api.BindRedisCacheRequest, scope string) *api.Problem {
	if target.ID == cacheApp.ID {
		return api.ErrValidation("a cache cannot be bound to itself")
	}
	if s.isManagedCacheApp(ctx, target.ID) {
		return api.ErrValidation(target.Slug + " is a Redis-compatible cache; a cache cannot be bound to another cache")
	}
	return s.redisBindingOverwrites(ctx, acct, cacheApp, target, req, scope)
}

// redisBindingOverwrites refuses a binding that would replace a variable the
// app already has, sealed or plain, unless it already holds this cache's URL
// (a rebind) or the caller asked to replace it. With replace, a plain
// variable of that name is removed so the app never has two values for it.
// A bind silently replaced another cache's REDIS_URL on prod (hunt
// 2026-11-28).
func (s *server) redisBindingOverwrites(ctx context.Context, acct state.Account, cacheApp, target state.App, req api.BindRedisCacheRequest, scope string) *api.Problem {
	url := api.ManagedValkeyURL(cacheApp.Slug)
	sealed, err := s.store.GetAppSecretInScope(ctx, acct.ID, target.ID, scope, req.EnvKey)
	if errors.Is(err, state.ErrNotFound) {
		sealed, err = nil, nil
	}
	plain, plainErr := s.plainAppVariable(ctx, acct.ID, target.ID, scope, req.EnvKey)
	if err = errors.Join(err, plainErr); err != nil {
		s.log.WarnContext(ctx, "apid: redis bind: read existing variable", "app_id", target.ID, "err", err)
		return api.ErrCapacity("could not check the app's existing variables; retry the bind")
	}
	if req.Replace {
		if plain != nil {
			if err := s.store.DeleteAppEnvInScope(ctx, acct.ID, target.ID, scope, req.EnvKey); err != nil {
				s.log.WarnContext(ctx, "apid: redis bind: remove plain variable", "app_id", target.ID, "err", err)
				return api.ErrCapacity("could not replace the app's existing variable; retry the bind")
			}
		}
		return nil
	}
	if plain == nil && (sealed == nil || sealedValueIs(sealed, url)) {
		return nil
	}
	return api.NewProblem(http.StatusConflict, "redis_binding_env_exists", "Variable already set",
		fmt.Sprintf("%s already has %s; binding %s would replace it", target.Slug, req.EnvKey, cacheApp.Slug)).
		WithHint(fmt.Sprintf("Bind under another name (gregale redis bind %s --app %s --env CACHE_URL), or replace it with --replace.", cacheApp.Slug, target.Slug))
}

// plainAppVariable returns the app's plain (unsealed) variable key in scope,
// or nil.
func (s *server) plainAppVariable(ctx context.Context, accountID, appID, scope, key string) (*state.AppEnv, error) {
	envs, err := s.store.ListAppEnvInScope(ctx, accountID, appID, scope)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return nil, err
	}
	for i := range envs {
		if envs[i].Key == key {
			return &envs[i], nil
		}
	}
	return nil, nil
}

// sealedValueIs reports whether a sealed variable holds value, by its HMAC
// fingerprint, so the value is never unsealed in apid.
func sealedValueIs(secret *state.AppSecret, value string) bool {
	key := hostHMACKeyBytes()
	if secret.ValueHash == "" || len(key) == 0 {
		return false
	}
	hash, err := secretbox.ValueFingerprint([]byte(value), key)
	return err == nil && hash == secret.ValueHash
}

// grantRedisCache lets app call the cache: binding grants the call
// (ADR-20261124174500), so a project workload reaches a cache outside its
// project under the default project policy.
func (s *server) grantRedisCache(ctx context.Context, acct state.Account, cacheApp, app state.App, envKey, source, scope string) *api.Problem {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok {
		return api.ErrCapacity("Redis-compatible caches are unavailable on this installation")
	}
	if problem := s.redisBoundInOtherEnvironment(ctx, cacheApp, app, scope); problem != nil {
		return problem
	}
	if err := grants.GrantManagedValkeyCache(ctx, state.ManagedValkeyCacheGrant{
		CacheAppID: cacheApp.ID, AppID: app.ID, AccountID: acct.ID, EnvKey: envKey, Source: source, Scope: scope}); err != nil {
		s.log.ErrorContext(ctx, "grant managed cache", "cache_app_id", cacheApp.ID, "app_id", app.ID, "err", err)
		return api.ErrCapacity("could not record the cache binding")
	}
	return nil
}

// unbindRedisCache revokes an app's grant to call the cache. The app keeps
// its connection variable until it is unset, or with ?unset_env=true loses
// it while it still holds this cache's URL; calls are refused from now on.
func (s *server) unbindRedisCache(w http.ResponseWriter, r *http.Request, acct state.Account) {
	cacheApp, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("Redis-compatible caches are unavailable on this installation"))
		return
	}
	target, ok := s.loadApp(w, r, acct, r.PathValue("app"))
	if !ok {
		return
	}
	grant, err := grants.GetManagedValkeyCacheGrant(r.Context(), cacheApp.ID, target.ID)
	if errors.Is(err, state.ErrNotFound) {
		s.refuseRedisChange(w, r, cacheApp, errRedisNotBound(cacheApp, target), nil)
		return
	}
	if err != nil {
		s.refuseRedisChange(w, r, cacheApp, api.ErrCapacity("could not read the cache binding"), err)
		return
	}
	out := api.RedisCacheUnbinding{Cache: cacheApp.Slug, App: target.Slug}
	// The variable goes first, while the binding is still listed: if this
	// fails the grant stays, and a retry (or the next deploy) finds it.
	if r.URL.Query().Get("unset_env") == "true" {
		unset, problem := s.unsetRedisBindingVariable(r, acct, cacheApp, target, state.ManagedValkeyGrantScope(grant.Scope), grant.EnvKey)
		if problem != nil {
			s.refuseRedisChange(w, r, cacheApp, problem, nil)
			return
		}
		out.EnvUnset = unset
	}
	if _, err := grants.RevokeManagedValkeyCacheGrant(r.Context(), cacheApp.ID, target.ID); err != nil && !errors.Is(err, state.ErrNotFound) {
		s.refuseRedisChange(w, r, cacheApp, api.ErrCapacity("could not remove the cache binding"), err)
		return
	}
	s.audit.Emit(r.Context(), "redis.unbound", &acct.ID, map[string]any{
		"cache_app_id": cacheApp.ID, "app_id": target.ID, "source": grant.Source, "env_unset": out.EnvUnset})
	writeJSON(w, http.StatusOK, out)
}

func errRedisNotBound(cacheApp, app state.App) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found",
		fmt.Sprintf("%s is not bound to Redis cache %s", app.Slug, cacheApp.Slug))
}

// unsetRedisBindingVariable removes the sealed variable a binding set while
// it still holds the cache's URL, as `env unset` does. A variable the app
// has since pointed elsewhere, or a binding that recorded none (made before
// bindings recorded their variable), is left alone and named in no reply.
func (s *server) unsetRedisBindingVariable(r *http.Request, acct state.Account, cacheApp, app state.App, scope, key string) (string, *api.Problem) {
	if key == "" {
		return "", nil
	}
	ctx := r.Context()
	sealed, err := s.store.GetAppSecretInScope(ctx, acct.ID, app.ID, scope, key)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (sealed == nil || !sealedValueIs(sealed, api.ManagedValkeyURL(cacheApp.Slug)))) {
		return "", nil
	}
	if err != nil {
		s.log.WarnContext(ctx, "apid: redis unbind: read variable", "app_id", app.ID, "err", err)
		return "", api.ErrCapacity("could not read the app's variable; retry the unbind")
	}
	previewRemoval, removesPreviewCopy := s.pendingPRPreviewRemoval(ctx, app, scope, key, true)
	change := s.beginConfigChange(r, acct, app, scope, "")
	revocation, err := s.store.DeleteAppSecretInScopeWithRevocation(ctx, acct.ID, app.ID, scope, key)
	if errors.Is(err, state.ErrNotFound) {
		s.abandonConfigChange(ctx, change)
		return "", nil
	}
	if err != nil {
		s.abandonConfigChange(ctx, change)
		s.log.WarnContext(ctx, "apid: redis unbind: unset variable", "app_id", app.ID, "err", err)
		return "", api.ErrCapacity("could not remove the app's variable; retry the unbind")
	}
	s.finishConfigChange(ctx, change, state.ConfigSourceSecretDelete, key, true)
	if err := s.afterSecretRevocation(ctx, acct, app, scope, key, revocation.ID, previewRemoval, removesPreviewCopy); err != nil {
		s.log.WarnContext(ctx, "apid: redis unbind: after unset", "app_id", app.ID, "err", err)
		return "", api.ErrCapacity("variable removed, but the app's snapshots could not be invalidated; retry the unbind")
	}
	return key, nil
}

func redisCacheResponse(app state.App, cache state.ManagedValkeyCache) api.RedisCache {
	return api.RedisCache{
		Name:           app.Slug,
		AppID:          app.ID,
		MemoryMB:       cache.MemoryMB,
		EvictionPolicy: cache.EvictionPolicy,
		IdleTimeoutS:   app.IdleTimeoutS,
		Engine:         "valkey",
		Host:           api.ManagedValkeyHost(app.Slug),
		Port:           api.ManagedValkeyPort,
		Status:         string(app.Status),
		CreatedAt:      cache.CreatedAt,
	}
}

// redisHandoffSource is the address a handoff replicates from: the cache's
// private service IP, so the copy does not depend on guest DNS, or its
// service name when the address cannot be read.
func (s *server) redisHandoffSource(ctx context.Context, app state.App) string {
	index, err := s.store.AppServiceAddressIndex(ctx, app.ID)
	if err == nil {
		if addr, ok := api.ServiceAddressForIndex(index); ok {
			return addr.String()
		}
	}
	s.log.Warn("apid: redis handoff falls back to the service name", "app_id", app.ID, "err", err)
	return api.ManagedValkeyHost(app.Slug)
}

// redisWakeWait bounds how long a resize or upgrade waits for a parked cache
// to wake before it hands off. Tests shorten it.
var redisWakeWait = 60 * time.Second

// redisEnsureRunning wakes the cache and waits until it has a running
// instance. A cache that does not wake in time is left unchanged.
func (s *server) redisEnsureRunning(ctx context.Context, acct state.Account, app state.App) *api.Problem {
	if _, err := s.store.RunningInstanceForApp(ctx, app.ID); err == nil {
		return nil
	} else if !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not read the Redis cache's running instance")
	}
	dep, problem := s.explicitWakeDeployment(ctx, app)
	if problem != nil {
		return problem
	}
	if _, err := s.enqueueExplicitAppWakeFor(ctx, acct, app, s.frozenInstanceToResume(ctx, app.ID, dep.ID)); err != nil {
		return api.ErrCapacity("could not wake the Redis cache")
	}
	deadline := time.Now().Add(redisWakeWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return api.ErrCapacity("request ended while the Redis cache was waking")
		case <-time.After(250 * time.Millisecond):
		}
		if _, err := s.store.RunningInstanceForApp(ctx, app.ID); err == nil {
			return nil
		}
	}
	return api.NewProblem(http.StatusServiceUnavailable, "cache_waking", "Redis cache is waking",
		"the cache did not wake in time; it is unchanged, retry the command")
}

// privateServiceTCPEnabled reports whether the data plane serves private
// service TCP (ADR-576), the only way an app reaches a managed cache. The
// switch defaults on and is a kill switch for when a node loses the listener;
// a server without runtime configuration counts it as on.
func (s *server) privateServiceTCPEnabled() bool {
	return s.runtimeBool(runtimeConfigPrivateServiceTCP, true)
}

// errPrivateServiceTCPOff refuses a cache that no app could connect to.
func errPrivateServiceTCPOff() *api.Problem {
	return api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented, "Redis-compatible caches unavailable",
		"managed Redis needs private TCP between services, which is not enabled on this Gregale installation right now; contact support, or set REDIS_URL to a Redis you run elsewhere")
}
