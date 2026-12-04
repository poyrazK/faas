package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) cacheSavedCheckApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.CacheSavedCheckStore, bool) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.App{}, nil, false
	}
	store, ok := s.store.(state.CacheSavedCheckStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("saved cache checks"))
	}
	return app, store, ok
}

func (s *server) writeCacheSavedCheckError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such saved cache check")
	case errors.Is(err, state.ErrCacheSavedCheckLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "cache_saved_check_limit",
			"Saved cache check limit reached", "Remove a saved check before adding another.").
			WithLimit(api.CacheSavedChecksMaxPerApp, api.CacheSavedChecksMaxPerApp))
	default:
		api.WriteProblem(w, api.ErrCapacity("saved cache checks"))
	}
}

func (s *server) listCacheSavedChecks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheSavedCheckApp(w, r, acct)
	if !ok {
		return
	}
	checks, err := store.ListCacheSavedChecks(r.Context(), app.ID)
	if err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, checks)
}

func (s *server) createCacheSavedCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheSavedCheckApp(w, r, acct)
	if !ok {
		return
	}
	var input api.CacheSavedCheckRequest
	if err := decodeJSONSized(r, &input, api.CacheInspectRequestMaxBytes); err != nil {
		api.WriteProblem(w, cacheCheckValidation("send a cache rule ID and a concrete public GET URL to inspect"))
		return
	}
	if !api.ValidDeploymentResponseCheckID(input.RuleID) {
		api.WriteProblem(w, cacheCheckValidation("choose an active cache rule to inspect"))
		return
	}
	rule, problem := s.findCacheCheckRule(r.Context(), app, input.RuleID)
	if problem == nil {
		problem = s.validateCacheInspection(r.Context(), app, rule, &input.Inspection)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	input.RuleID = rule.ID
	check, err := store.CreateCacheSavedCheck(r.Context(), app.ID, input)
	if err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, check)
}

func (s *server) runCacheSavedCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheSavedCheckApp(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("check_id"))
	if err != nil {
		s.notFound(w, "no such saved cache check")
		return
	}
	allGateways := r.URL.Query().Get("all_gateways")
	switch allGateways {
	case "", "false", "true":
	default:
		api.WriteProblem(w, cacheCheckValidation("all_gateways must be true or false"))
		return
	}
	check, err := store.GetCacheSavedCheck(r.Context(), app.ID, id.String())
	if err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	run := s.inspectSavedCacheCheck(r.Context(), app, check, allGateways == "true")
	check, err = store.RecordCacheSavedCheckRun(r.Context(), app.ID, id.String(), run)
	if err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	// The store retains the latest run for the saved check. This response
	// belongs to the request that ran the inspection, even when it finishes later.
	check.LastRun = &run
	writeJSON(w, http.StatusOK, check)
}

func (s *server) inspectSavedCacheCheck(ctx context.Context, app state.App, check api.CacheSavedCheck, allGateways bool) api.CacheSavedCheckRun {
	run := api.CacheSavedCheckRun{
		CheckedAt: time.Now().UTC().Truncate(time.Microsecond), ExpectedContentVersion: check.ExpectedContentVersion,
	}
	rule, problem := s.findCacheCheckRule(ctx, app, check.RuleID)
	if problem == nil {
		problem = s.validateCacheInspection(ctx, app, rule, &check.Inspection)
	}
	if problem != nil {
		run.NeedsUpdate = problem.Status == http.StatusNotFound || problem.Status == http.StatusUnprocessableEntity
		run.Detail = problem.Detail
		return run
	}
	if allGateways {
		run.Gateways = s.inspectCacheAcrossGateways(ctx, app, rule.ID, check.Inspection)
		if len(run.Gateways) == 0 {
			run.Detail = "Gregale could not discover the serving gateways. Try again."
		}
		return run
	}
	result := s.inspectCacheMetadata(ctx, app, rule.ID, check.Inspection)
	run.Result = &result
	return run
}

func (s *server) setCacheSavedCheckVersion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheSavedCheckApp(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("check_id"))
	if err != nil {
		s.notFound(w, "no such saved cache check")
		return
	}
	var input api.CacheSavedCheckVersionRequest
	if err := decodeJSONSized(r, &input, 1024); err != nil || input.ExpectedContentVersion == nil {
		api.WriteProblem(w, cacheCheckValidation("send an expected content version or an empty string to clear it"))
		return
	}
	version := *input.ExpectedContentVersion
	if version != "" && !api.ValidCacheRefreshReleaseID(version) {
		api.WriteProblem(w, cacheCheckValidation("use at most 128 visible ASCII characters, excluding commas and spaces"))
		return
	}
	check, err := store.SetCacheSavedCheckVersion(r.Context(), app.ID, id.String(), version)
	if err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

func (s *server) deleteCacheSavedCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.cacheSavedCheckApp(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("check_id"))
	if err != nil {
		s.notFound(w, "no such saved cache check")
		return
	}
	if err := store.DeleteCacheSavedCheck(r.Context(), app.ID, id.String()); err != nil {
		s.writeCacheSavedCheckError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
