package apidserver

// POST /v1/redis/{name}/sessions: the session `gregale redis connect` opens
// (ADR-20261116192126 amendment 6). It is an interactive, non-tty task of an
// app bound to the cache, running the ADR-1037 port-forward built-in to the
// cache's service address; the CLI relays a local port over it. A caller
// without deploy:write, or one asking for read_only, gets a session whose
// cache commands the service proxy holds to reads.

import (
	"net/http"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apptaskattach"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) createRedisSession(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	var req api.CreateRedisSessionRequest
	if err := decodeJSONSized(r, &req, api.AppTaskRequestMaxBytes); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid Redis session request body"))
		return
	}
	cacheApp, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	grant, problem := s.redisSessionCarrier(r, cacheApp, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	app, ok := s.loadApp(w, r, acct, grant.AppSlug)
	if !ok {
		return
	}
	readOnly := req.ReadOnly || !redisTaskReaderMaySeeData(r)
	environment := api.RedisBindingEnvironment(grant.Scope)
	resolved, problem := api.CreateAppTaskRequest{
		Command:     []string{api.AppTaskPortForwardCommand, api.ManagedValkeyAddr(cacheApp.Slug)},
		Interactive: true,
		Environment: environment,
	}.Resolve()
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	token, problem := apptaskattach.Mint(s.interactiveAppTasksEnabled)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	row, problem := s.admitAppTaskSession(r, acct, app, resolved, token, readOnly)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	task := appTaskResponse(row)
	apptaskattach.Respond(w, &task, app.Slug, token)
	writeJSON(w, http.StatusAccepted, api.RedisSessionResponse{
		Cache: cacheApp.Slug, App: app.Slug, Environment: environment, ReadOnly: readOnly,
		Address: api.ManagedValkeyAddr(cacheApp.Slug), Task: task,
	})
}

// redisSessionCarrier picks the binding whose app carries the session: the
// one for req.App, else the first bound app by name, among the bindings
// serving req.Environment (production when empty).
func (s *server) redisSessionCarrier(r *http.Request, cacheApp state.App, req api.CreateRedisSessionRequest) (state.ManagedValkeyCacheGrant, *api.Problem) {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok {
		return state.ManagedValkeyCacheGrant{}, api.ErrCapacity("Redis sessions need managed cache bindings")
	}
	rows, err := grants.ListManagedValkeyCacheGrants(r.Context(), cacheApp.ID)
	if err != nil {
		s.log.WarnContext(r.Context(), "apid: list managed cache bindings", "cache_app_id", cacheApp.ID, "err", err)
		return state.ManagedValkeyCacheGrant{}, api.ErrCapacity("could not load the cache's bindings")
	}
	environment := api.RedisBindingEnvironment(req.Environment)
	var candidates []state.ManagedValkeyCacheGrant
	for _, row := range rows {
		if api.RedisBindingEnvironment(row.Scope) == environment && (req.App == "" || row.AppSlug == req.App) {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 {
		return state.ManagedValkeyCacheGrant{}, errRedisSessionNotBound(cacheApp.Slug, req.App, environment)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].AppSlug < candidates[j].AppSlug })
	return candidates[0], nil
}

// errRedisSessionNotBound answers a session no binding can carry.
func errRedisSessionNotBound(cache, app, environment string) *api.Problem {
	where := "production"
	if environment != "" {
		where = "environment " + environment
	}
	detail := "no app is bound to Redis cache " + cache + " for " + where
	hint := "Bind one first: gregale redis bind " + cache + " --app APP"
	if app != "" {
		detail = "app " + app + " is not bound to Redis cache " + cache + " for " + where
		hint = "Bind it first: gregale redis bind " + cache + " --app " + app
	}
	if environment != "" {
		hint += " --environment " + environment
	}
	return api.NewProblem(http.StatusConflict, "redis_not_bound", "Cache not bound", detail).WithHint(hint + ". The session runs inside a bound app's network.")
}
