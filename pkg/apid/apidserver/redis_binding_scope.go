package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// redisBindingScope maps a bind's environment to the variable scope the
// binding writes and serves (ADR-20261116192126 amendment 5). Empty, and the
// production names, are production. Another environment must exist in the
// app's project: a standalone app has production only.
func (s *server) redisBindingScope(ctx context.Context, acct state.Account, app state.App, environment string) (string, *api.Problem) {
	if state.IsProductionScope(environment) {
		return api.DefaultEnvScope, nil
	}
	if problem := api.ValidateScope(environment); problem != nil {
		return "", problem
	}
	if app.ProjectID == "" {
		return "", api.ErrValidation(fmt.Sprintf("%s is not in a project, so it has no %s environment; bind it without --environment", app.Slug, environment))
	}
	_, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, app.ProjectID, environment)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found",
			fmt.Sprintf("%s's project has no %s environment", app.Slug, environment))
	case err != nil:
		s.log.WarnContext(ctx, "apid: redis bind: read environment", "app_id", app.ID, "err", err)
		return "", api.ErrCapacity("could not read the project's environments; retry the bind")
	}
	return environment, nil
}

// dropClonedCacheVariables removes from a new environment the cache URLs that
// copying the source environment's variables brought along. A cache binding
// serves one environment, so those URLs would only be refused; the new
// environment gets a cache when one is bound to it (gregale redis bind
// --environment). It reports each removed variable as "app KEY". A failure
// is logged and leaves the variable: the service proxy refuses it anyway.
func (s *server) dropClonedCacheVariables(ctx context.Context, acct state.Account, apps []state.App, source, target string) []string {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok || len(apps) == 0 {
		return nil
	}
	all, err := grants.ListAccountManagedValkeyCacheGrants(ctx, acct.ID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: environment clone: list cache bindings", "err", err)
		return nil
	}
	members := make(map[string]state.App, len(apps))
	for _, app := range apps {
		members[app.ID] = app
	}
	var removed []string
	for _, grant := range all {
		app, member := members[grant.AppID]
		if !member || grant.EnvKey == "" || !state.ManagedValkeyGrantAllows(grant.Scope, source) {
			continue
		}
		cache, err := s.store.AppByID(ctx, grant.CacheAppID)
		if err != nil {
			s.log.WarnContext(ctx, "apid: environment clone: load cache", "cache_app_id", grant.CacheAppID, "err", err)
			continue
		}
		if s.dropCacheVariable(ctx, acct, app, target, grant.EnvKey, cache.Slug) {
			removed = append(removed, app.Slug+" "+grant.EnvKey)
		}
	}
	return removed
}

// redisBoundInOtherEnvironment refuses binding app to the cache for scope
// while it is bound for another environment. An app holds one binding per
// cache, so the upsert moved the binding: binding staging took production's
// access away while production kept the URL (code review 2026-12-05). One
// cache serving two environments is what amendment 5 rules out anyway.
func (s *server) redisBoundInOtherEnvironment(ctx context.Context, cacheApp, app state.App, scope string) *api.Problem {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok {
		return nil
	}
	grant, err := grants.GetManagedValkeyCacheGrant(ctx, cacheApp.ID, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		s.log.WarnContext(ctx, "apid: redis bind: read binding", "cache_app_id", cacheApp.ID, "app_id", app.ID, "err", err)
		return api.ErrCapacity("could not read the cache binding; retry the bind")
	}
	bound := state.ManagedValkeyGrantScope(grant.Scope)
	if bound == state.ManagedValkeyGrantScope(scope) || (state.IsProductionScope(bound) && state.IsProductionScope(scope)) {
		return nil
	}
	environment := api.RedisBindingEnvironment(bound)
	if environment == "" {
		environment = "production"
	}
	return api.NewProblem(http.StatusConflict, "redis_bound_other_environment", "Cache bound to another environment",
		fmt.Sprintf("%s is bound to %s for its %s environment; a cache serves one environment of an app", cacheApp.Slug, app.Slug, environment)).
		WithHint(fmt.Sprintf("Create a separate cache for this environment, or unbind it first: gregale redis unbind %s --app %s", cacheApp.Slug, app.Slug))
}

// revokeEnvironmentCacheGrants removes the cache bindings that served a
// deleted environment of a project. Its variables went with the environment;
// a grant left behind would let a later environment of the same name connect
// without a bind. A failure is logged: the environment is already gone.
func (s *server) revokeEnvironmentCacheGrants(ctx context.Context, acct state.Account, projectID, scope string) {
	grants, ok := s.store.(state.ManagedValkeyGrantStore)
	if !ok || state.IsProductionScope(scope) {
		return
	}
	apps, err := s.store.AppsForProject(ctx, acct.ID, projectID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: environment delete: list project apps", "project_id", projectID, "err", err)
		return
	}
	members := make(map[string]bool, len(apps))
	for _, app := range apps {
		members[app.ID] = true
	}
	all, err := grants.ListAccountManagedValkeyCacheGrants(ctx, acct.ID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: environment delete: list cache bindings", "project_id", projectID, "err", err)
		return
	}
	for _, grant := range s.deletedProjectAppCacheGrants(ctx, acct, projectID) {
		members[grant.AppID] = true
		all = append(all, grant)
	}
	for _, grant := range all {
		if !members[grant.AppID] || state.ManagedValkeyGrantScope(grant.Scope) != scope {
			continue
		}
		if _, err := grants.RevokeManagedValkeyCacheGrant(ctx, grant.CacheAppID, grant.AppID); err != nil && !errors.Is(err, state.ErrNotFound) {
			s.log.WarnContext(ctx, "apid: environment delete: revoke cache binding", "cache_app_id", grant.CacheAppID, "app_id", grant.AppID, "err", err)
		}
	}
}

// deletedProjectAppCacheGrants lists the cache grants held by the project's
// soft-deleted apps, which the account listing leaves out. Without them a
// deleted environment's grant survived on a deleted app, and restoring the
// app reconnected a later environment of the same name without a bind.
func (s *server) deletedProjectAppCacheGrants(ctx context.Context, acct state.Account, projectID string) []state.ManagedValkeyCacheGrant {
	store, ok := s.store.(state.ManagedValkeyStore)
	reader, isReader := s.store.(state.ManagedValkeyDeletedGrantsReader)
	if !ok || !isReader {
		return nil
	}
	caches, err := store.ListManagedValkeyCaches(ctx, acct.ID)
	if err != nil {
		s.log.WarnContext(ctx, "apid: environment delete: list caches", "project_id", projectID, "err", err)
		return nil
	}
	var out []state.ManagedValkeyCacheGrant
	inProject := map[string]bool{}
	for _, cache := range caches {
		held, err := reader.ListManagedValkeyCacheGrantsOfDeletedApps(ctx, cache.AppID)
		if err != nil {
			s.log.WarnContext(ctx, "apid: environment delete: list deleted apps' bindings", "cache_app_id", cache.AppID, "err", err)
			continue
		}
		for _, grant := range held {
			member, seen := inProject[grant.AppID]
			if !seen {
				app, err := s.store.AppByID(ctx, grant.AppID)
				member = err == nil && app.ProjectID == projectID
				inProject[grant.AppID] = member
			}
			if member {
				out = append(out, grant)
			}
		}
	}
	return out
}

// cacheVariableValues are the values a binding writes for cache: the URL a
// bind sets, and the shapes a Compose import keeps from the consumer's own
// value (a database index, host:port or a bare host; composeRedisValue).
func cacheVariableValues(cache string) []string {
	url := api.ManagedValkeyURL(cache)
	values := []string{url, api.ManagedValkeyAddr(cache), api.ManagedValkeyHost(cache)}
	for db := 0; db < 16; db++ {
		values = append(values, fmt.Sprintf("%s/%d", url, db))
	}
	return values
}

// dropCacheVariable removes key from app's scope while it still holds one of
// cache's values (cacheVariableValues), sealed or plain. Anything else under
// that name is the customer's own value and stays.
func (s *server) dropCacheVariable(ctx context.Context, acct state.Account, app state.App, scope, key, cache string) bool {
	values := cacheVariableValues(cache)
	sealed, err := s.store.GetAppSecretInScope(ctx, acct.ID, app.ID, scope, key)
	if err == nil && sealed != nil && slices.ContainsFunc(values, func(v string) bool { return sealedValueIs(sealed, v) }) {
		if err := s.store.DeleteAppSecretInScope(ctx, acct.ID, app.ID, scope, key); err != nil {
			s.log.WarnContext(ctx, "apid: environment clone: remove cache secret", "app_id", app.ID, "err", err)
			return false
		}
		return true
	}
	plain, err := s.plainAppVariable(ctx, acct.ID, app.ID, scope, key)
	if err != nil || plain == nil || !slices.Contains(values, plain.Value) {
		return false
	}
	if err := s.store.DeleteAppEnvInScope(ctx, acct.ID, app.ID, scope, key); err != nil {
		s.log.WarnContext(ctx, "apid: environment clone: remove cache variable", "app_id", app.ID, "err", err)
		return false
	}
	return true
}
