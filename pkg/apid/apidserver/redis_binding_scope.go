package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"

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
		if s.dropCacheVariable(ctx, acct, app, target, grant.EnvKey, api.ManagedValkeyURL(cache.Slug)) {
			removed = append(removed, app.Slug+" "+grant.EnvKey)
		}
	}
	return removed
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
	for _, grant := range all {
		if !members[grant.AppID] || state.ManagedValkeyGrantScope(grant.Scope) != scope {
			continue
		}
		if _, err := grants.RevokeManagedValkeyCacheGrant(ctx, grant.CacheAppID, grant.AppID); err != nil && !errors.Is(err, state.ErrNotFound) {
			s.log.WarnContext(ctx, "apid: environment delete: revoke cache binding", "cache_app_id", grant.CacheAppID, "app_id", grant.AppID, "err", err)
		}
	}
}

// dropCacheVariable removes key from app's scope while it still holds url,
// sealed or plain. Anything else under that name is the customer's own value
// and stays.
func (s *server) dropCacheVariable(ctx context.Context, acct state.Account, app state.App, scope, key, url string) bool {
	sealed, err := s.store.GetAppSecretInScope(ctx, acct.ID, app.ID, scope, key)
	if err == nil && sealed != nil && sealedValueIs(sealed, url) {
		if err := s.store.DeleteAppSecretInScope(ctx, acct.ID, app.ID, scope, key); err != nil {
			s.log.WarnContext(ctx, "apid: environment clone: remove cache secret", "app_id", app.ID, "err", err)
			return false
		}
		return true
	}
	plain, err := s.plainAppVariable(ctx, acct.ID, app.ID, scope, key)
	if err != nil || plain == nil || plain.Value != url {
		return false
	}
	if err := s.store.DeleteAppEnvInScope(ctx, acct.ID, app.ID, scope, key); err != nil {
		s.log.WarnContext(ctx, "apid: environment clone: remove cache variable", "app_id", app.ID, "err", err)
		return false
	}
	return true
}
