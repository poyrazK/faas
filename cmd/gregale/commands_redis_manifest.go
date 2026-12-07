package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// manifestRedisClient is what a deploy needs to apply gregale.yaml `caches:`.
type manifestRedisClient interface {
	ListRedisCaches(context.Context) (api.ListRedisCachesResponse, error)
	CreateRedisCache(context.Context, api.CreateRedisCacheRequest) (api.RedisCache, error)
	BindRedisCache(context.Context, string, api.BindRedisCacheRequest) (api.RedisCacheBinding, error)
	UnbindRedisCacheUnsetEnv(context.Context, string, string) (api.RedisCacheUnbinding, error)
}

// deployManifestRedisCaches applies gregale.yaml `caches:` to slug
// (ADR-20261116192126 amendment 3). It runs after the app exists and before
// the upload, so the deployment starts with the cache's URL:
//
//   - a missing cache is created when its entry has `create:`, and fails
//     the deploy otherwise; this runs first, so a refused create changes
//     no binding;
//   - a manifest binding the manifest no longer declares is removed, with
//     the variable it set, before any bind, so a variable can move to
//     another cache;
//   - each declared cache is bound, unless the manifest already bound it
//     under the same variable. A cache bound to the app by hand or by
//     Compose stays as it is: the deploy neither rebinds nor owns it.
//
// `create:` applies only at creation: an existing cache with other settings
// is left as it is, with a note naming the resize. Bindings made by hand or
// by Compose are never removed. Caches bind the default scope, so only a
// production deploy applies them.
func deployManifestRedisCaches(ctx context.Context, client manifestRedisClient, slug, cwd, environment string) error {
	if strings.TrimSpace(environment) != "" {
		return nil
	}
	manifest, present, err := gregalemanifest.Load(cwd)
	if err != nil || !present || manifest == nil {
		return err
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	declared := manifest.CachesFor(slug)
	caches, err := client.ListRedisCaches(ctx)
	if err != nil {
		if len(declared) == 0 {
			// Nothing declared and no cache listing (no managed Redis on this
			// account, or a deploy-only credential): nothing to remove either.
			return nil
		}
		if readRefused(err) {
			return fmt.Errorf("gregale.yaml binds caches to %q, which needs a credential that may set the app's secrets; a deploy token or a deploy:write key cannot: %w", slug, err)
		}
		return fmt.Errorf("list Redis caches for %q: %w", slug, err)
	}
	byName := make(map[string]api.RedisCache, len(caches.Caches))
	for _, cache := range caches.Caches {
		byName[cache.Name] = cache
	}
	for _, dependency := range declared {
		if err := ensureManifestRedisCache(ctx, client, slug, dependency, byName); err != nil {
			return err
		}
	}
	if err := pruneManifestRedisBindings(ctx, client, slug, caches.Caches, declared); err != nil {
		return err
	}
	for _, dependency := range declared {
		if err := bindManifestRedisCache(ctx, client, slug, dependency, byName); err != nil {
			return err
		}
	}
	return nil
}

// manifestRedisBinding returns slug's binding of cache, if any.
func manifestRedisBinding(cache api.RedisCache, slug string) (api.RedisCacheBindingInfo, bool) {
	for _, binding := range cache.Bindings {
		if binding.App == slug {
			return binding, true
		}
	}
	return api.RedisCacheBindingInfo{}, false
}

// pruneManifestRedisBindings removes slug's manifest bindings that the
// manifest no longer declares, or declares under another variable.
func pruneManifestRedisBindings(ctx context.Context, client manifestRedisClient, slug string, caches []api.RedisCache, declared []gregalemanifest.CacheDependency) error {
	want := make(map[string]string, len(declared))
	for _, dependency := range declared {
		want[strings.TrimSpace(dependency.Cache)] = dependency.EffectiveEnvironmentKey()
	}
	for _, cache := range caches {
		binding, ok := manifestRedisBinding(cache, slug)
		if !ok || binding.Source != api.RedisBindingSourceManifest {
			continue
		}
		if key, kept := want[cache.Name]; kept && key == binding.EnvKey {
			continue
		}
		out, err := client.UnbindRedisCacheUnsetEnv(ctx, cache.Name, slug)
		if isNotFound(err) {
			continue // unbound since the listing
		}
		if err != nil {
			return fmt.Errorf("unbind Redis cache %s from %s (no longer in gregale.yaml): %w", cache.Name, slug, err)
		}
		removed := ""
		if out.EnvUnset != "" {
			removed = "; removed " + out.EnvUnset
		}
		_, _ = fmt.Fprintf(osStdout, "  ✓ %s: Redis cache %s unbound (not in gregale.yaml)%s\n", slug, cache.Name, removed)
	}
	return nil
}

// ensureManifestRedisCache creates the entry's cache when it is missing.
func ensureManifestRedisCache(ctx context.Context, client manifestRedisClient, slug string, dependency gregalemanifest.CacheDependency, byName map[string]api.RedisCache) error {
	name := strings.TrimSpace(dependency.Cache)
	cache, exists := byName[name]
	switch {
	case !exists && dependency.Create == nil:
		// The name may belong to an app that is not a cache; creating it
		// then answers "name taken" (prod hunt 2026-12-05), so say so.
		return fmt.Errorf("gregale.yaml binds Redis cache %q to %s, but no cache has that name; add `create: true` under it, or create it with `gregale redis create %s` (if an app already uses the name, pick another cache name)", name, slug, name)
	case !exists:
		created, err := client.CreateRedisCache(ctx, dependency.Create.Request(name))
		if problemStatus(err) == http.StatusConflict {
			return fmt.Errorf("create Redis cache %s for %s: an app that is not a Redis cache already uses the name %q; name the cache something else in gregale.yaml: %w", name, slug, name, err)
		}
		if err != nil {
			return fmt.Errorf("create Redis cache %s for %s: %w", name, slug, err)
		}
		_, _ = fmt.Fprintf(osStdout, "  ✓ Redis cache %s created (%d MB)\n", created.Name, created.MemoryMB)
		byName[name] = created
	case dependency.Create != nil:
		if note := manifestRedisDrift(cache, *dependency.Create); note != "" {
			PrintWarn(osStderr, "%s", note)
		}
	}
	return nil
}

// bindManifestRedisCache binds the entry's cache to the app as a manifest
// binding. A binding the app already has from the manifest under the same
// variable needs nothing; one made by hand or by Compose is left alone.
func bindManifestRedisCache(ctx context.Context, client manifestRedisClient, slug string, dependency gregalemanifest.CacheDependency, byName map[string]api.RedisCache) error {
	name := strings.TrimSpace(dependency.Cache)
	key := dependency.EffectiveEnvironmentKey()
	if binding, ok := manifestRedisBinding(byName[name], slug); ok {
		switch {
		case binding.Source == api.RedisBindingSourceManifest && binding.EnvKey == key:
			return nil
		case binding.Source != api.RedisBindingSourceManifest && (binding.EnvKey == key || binding.EnvKey == ""):
			return nil
		case binding.Source != api.RedisBindingSourceManifest:
			PrintWarn(osStderr, "%s: Redis cache %s is bound by hand as %s, and gregale.yaml asks for %s; the deploy leaves it. To let gregale.yaml manage it: gregale redis unbind %s --app %s",
				slug, name, binding.EnvKey, key, name, slug)
			return nil
		}
	}
	if err := bindRedisCacheCompat(ctx, client, name, api.BindRedisCacheRequest{App: slug, EnvKey: key, Source: api.RedisBindingSourceManifest}); err != nil {
		return fmt.Errorf("bind Redis cache %s to %s as %s: %w", name, slug, key, err)
	}
	_, _ = fmt.Fprintf(osStdout, "  ✓ %s: Redis cache %s bound as %s\n", slug, name, key)
	return nil
}

// redisBinder is the bind half of the API client.
type redisBinder interface {
	BindRedisCache(context.Context, string, api.BindRedisCacheRequest) (api.RedisCacheBinding, error)
}

// bindRedisCacheCompat binds, and against an apid from before binding
// sources (which refuses the unknown `source` field) binds again without
// it: the binding then counts as made by hand, so a later deploy never
// removes it.
func bindRedisCacheCompat(ctx context.Context, client redisBinder, name string, req api.BindRedisCacheRequest) error {
	_, err := client.BindRedisCache(ctx, name, req)
	var apiErr *APIError
	if err != nil && req.Source != "" && errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusBadRequest &&
		strings.Contains(apiErr.Problem.Detail, `unknown field "source"`) {
		req.Source = ""
		_, err = client.BindRedisCache(ctx, name, req)
	}
	return err
}

// manifestRedisDrift describes the settings of an existing cache that
// differ from its entry's create block, and the resize that applies them.
// A deploy never resizes a cache: a resize moves it to a new VM and closes
// its connections.
func manifestRedisDrift(cache api.RedisCache, create gregalemanifest.CacheCreate) string {
	var differs, flags []string
	if create.MemoryMB != 0 && create.MemoryMB != cache.MemoryMB {
		differs = append(differs, fmt.Sprintf("memory %d MB (gregale.yaml: %d)", cache.MemoryMB, create.MemoryMB))
		flags = append(flags, fmt.Sprintf("--memory %d", create.MemoryMB))
	}
	if policy := strings.TrimSpace(create.EvictionPolicy); policy != "" && policy != cache.EvictionPolicy {
		differs = append(differs, fmt.Sprintf("eviction policy %s (gregale.yaml: %s)", cache.EvictionPolicy, policy))
		flags = append(flags, "--eviction-policy "+policy)
	}
	if create.IdleTimeoutS != 0 && create.IdleTimeoutS != cache.IdleTimeoutS {
		differs = append(differs, fmt.Sprintf("idle timeout %d s (gregale.yaml: %d)", cache.IdleTimeoutS, create.IdleTimeoutS))
		flags = append(flags, fmt.Sprintf("--idle-timeout %d", create.IdleTimeoutS))
	}
	if len(differs) == 0 {
		return ""
	}
	return fmt.Sprintf("Redis cache %s has %s; create: applies only when a deploy creates the cache. To change it: gregale redis resize %s %s",
		cache.Name, strings.Join(differs, ", "), cache.Name, strings.Join(flags, " "))
}

// manifestRedisPlanLines describes gregale.yaml `caches:` for slug in the
// deployment plan, without calling the API.
func manifestRedisPlanLines(cwd, slug, environment string) []string {
	if strings.TrimSpace(environment) != "" {
		return nil
	}
	manifest, present, err := gregalemanifest.Load(cwd)
	if err != nil || !present {
		return nil
	}
	var lines []string
	for _, dependency := range manifest.CachesFor(slug) {
		line := fmt.Sprintf("%s as %s", strings.TrimSpace(dependency.Cache), dependency.EffectiveEnvironmentKey())
		if dependency.Create != nil {
			memory := dependency.Create.MemoryMB
			if memory == 0 {
				memory = api.ManagedValkeyDefaultMemoryMB
			}
			line += fmt.Sprintf(" (created at %d MB if missing)", memory)
		}
		lines = append(lines, line)
	}
	return lines
}
