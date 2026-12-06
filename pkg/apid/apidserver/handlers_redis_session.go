package apidserver

// POST /v1/redis/{name}/sessions: the session `gregale redis connect` opens
// (ADR-20261116192126 amendment 6). It is an interactive, non-tty task of an
// app bound to the cache, running the ADR-1037 port-forward built-in to the
// cache's service address; the CLI relays a local port over it. A caller
// without deploy:write, or one asking for read_only, gets a session whose
// cache commands the service proxy holds to reads.

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apptaskattach"
	"github.com/onebox-faas/faas/pkg/apid/rediscache"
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
	if ok && app.ID != grant.AppID {
		s.notFound(w, "no such app")
		return
	}
	if !ok {
		return
	}
	readOnly, problem := rediscache.SessionReadOnly(req.ReadOnly, redisTaskReaderMaySeeData(r), s.redisReadOnlySessionsEnabled)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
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

// cancelRedisSession ends a session's task (DELETE
// /v1/redis/{name}/sessions/{id}?app=APP), which `gregale redis connect`
// asks for when the attach fails. A key without deploy:write may open a
// read-only session, so it may also end one; any other task stays behind the
// app task route's deploy:write.
func (s *server) cancelRedisSession(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	cacheApp, _, ok := s.loadRedisCache(w, r, acct)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.URL.Query().Get("app"))
	if !ok {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		s.notFound(w, "no such Redis session")
		return
	}
	row, err := s.store.AppTaskByID(r.Context(), acct.ID, app.ID, id)
	if errors.Is(err, state.ErrNotFound) || (err == nil && !rediscache.IsSessionTask(row.Command, cacheApp.Slug)) {
		s.notFound(w, "no such Redis session")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load the Redis session"))
		return
	}
	if !redisTaskReaderMaySeeData(r) && !s.redisSessionReadOnly(r, id) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"ending a full Redis session needs a key with deploy:write"))
		return
	}
	row, err = s.store.RequestAppTaskCancellation(r.Context(), acct.ID, app.ID, id, time.Now().UTC())
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not end the Redis session"))
		return
	}
	writeJSON(w, http.StatusAccepted, appTaskResponse(row))
}

// redisSessionReadOnly reports whether the session task's attach record is
// read-only; an unreadable record is not.
func (s *server) redisSessionReadOnly(r *http.Request, taskID string) bool {
	attach, ok := s.store.(state.AppTaskAttachStore)
	if !ok {
		return false
	}
	record, err := attach.AppTaskAttachByTask(r.Context(), taskID)
	return err == nil && record.RedisReadOnly
}

// redisSessionCarrier picks the binding whose app carries the session: the
// one for req.App, else the first live bound app by name, among the bindings
// serving req.Environment (production when empty). A deleted app's binding
// is passed over so another bound app can carry the session.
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
	carriers, problem := rediscache.SessionCarriers(rows, cacheApp.Slug, req.App, req.Environment)
	if problem != nil {
		return state.ManagedValkeyCacheGrant{}, problem
	}
	if req.App != "" {
		return carriers[0], nil
	}
	for _, carrier := range carriers {
		app, err := s.store.AppByID(r.Context(), carrier.AppID)
		if err == nil && app.Status != state.AppDeleted {
			return carrier, nil
		}
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			s.log.WarnContext(r.Context(), "apid: load Redis session carrier", "app_id", carrier.AppID, "err", err)
			return state.ManagedValkeyCacheGrant{}, api.ErrCapacity("could not load the cache's bound apps")
		}
	}
	return state.ManagedValkeyCacheGrant{}, rediscache.ErrSessionNotBound(cacheApp.Slug, "", api.RedisBindingEnvironment(req.Environment))
}
