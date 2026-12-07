package mcpmanagement

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// gregale_plan_redis gives an agent the Redis-compatible cache the CLI and
// Compose already provide (prod hunt 2026-12-05: MCP could provision a
// bucket or Postgres but no cache). Apply creates the cache when it is
// missing and binds it to the app's production environment.

type planRedisArgs struct {
	App      string `json:"app" jsonschema:"App slug"`
	Cache    string `json:"cache,omitempty" jsonschema:"Cache name; default <app>-cache. An existing cache of the account is reused"`
	MemoryMB int    `json:"memory_mb,omitempty" jsonschema:"Size of a new cache in MB, a multiple of 32; default 128"`
	EnvKey   string `json:"env_key,omitempty" jsonschema:"Variable that receives the redis:// URL; default REDIS_URL"`
	Reason   string `json:"reason" jsonschema:"Why; at most 280 characters"`
}

// redisPlan is what a reviewed cache provision creates and binds.
type redisPlan struct {
	Cache    string `json:"cache"`
	MemoryMB int    `json:"memory_mb,omitempty"`
	EnvKey   string `json:"env_key"`
}

var (
	redisCacheName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)
	redisEnvKey    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

func (m *management) planRedis(ctx context.Context, args planRedisArgs) (any, error) {
	spec, err := redisPlanFromArgs(args)
	if err != nil {
		return nil, err
	}
	p, err := m.provisionBase(ctx, args.App, args.Reason, "redis")
	if err != nil {
		return nil, err
	}
	p.Provision.Redis = &spec
	p.Provision.Command = redisPlanCommand(args.App, spec)
	cache, err := m.client.GetRedisCache(ctx, spec.Cache)
	switch {
	case err == nil:
		for _, binding := range cache.Bindings {
			if binding.App == args.App && binding.Environment == "" {
				p.Provision.AlreadyAttached = true
			}
		}
		p.TrafficEffect = "Bind the existing cache " + spec.Cache + " to " + args.App + " as " + spec.EnvKey + "; running instances receive it on their next start."
	case notFound(err):
		p.TrafficEffect = "Create the private cache " + spec.Cache + " and bind it to " + args.App + " as " + spec.EnvKey + "; running instances receive it on their next start."
	default:
		return nil, err
	}
	return m.savePlan(p)
}

// redisPlanFromArgs validates the arguments and fills the defaults.
func redisPlanFromArgs(args planRedisArgs) (redisPlan, error) {
	spec := redisPlan{Cache: strings.TrimSpace(args.Cache), MemoryMB: args.MemoryMB, EnvKey: strings.TrimSpace(args.EnvKey)}
	if spec.Cache == "" {
		spec.Cache = strings.TrimRight(args.App, "-")
		if len(spec.Cache) > 34 {
			spec.Cache = strings.TrimRight(spec.Cache[:34], "-")
		}
		spec.Cache += "-cache"
	}
	if spec.EnvKey == "" {
		spec.EnvKey = "REDIS_URL"
	}
	if !redisCacheName.MatchString(spec.Cache) {
		return redisPlan{}, invalid("invalid_argument", "cache must be 3-40 lowercase letters, digits and hyphens")
	}
	if !redisEnvKey.MatchString(spec.EnvKey) {
		return redisPlan{}, invalid("invalid_argument", "env_key must be a variable name: letters, digits and underscores")
	}
	if spec.MemoryMB != 0 && (spec.MemoryMB < api.ManagedValkeyMinMemoryMB || spec.MemoryMB%api.ManagedValkeyMemoryStepMB != 0) {
		return redisPlan{}, invalid("invalid_argument", "memory_mb must be a multiple of "+strconv.Itoa(api.ManagedValkeyMemoryStepMB)+", at least "+strconv.Itoa(api.ManagedValkeyMinMemoryMB))
	}
	return spec, nil
}

// redisPlanCommand is the bind's CLI equivalent the review shows; apply
// runs `redis create` first when the cache is missing.
func redisPlanCommand(app string, spec redisPlan) []string {
	return []string{"redis", "bind", spec.Cache, "--app", app, "--env", spec.EnvKey}
}

// applyRedis creates the reviewed cache when it is missing and binds it.
// Both steps are idempotent: a repeated apply finds the cache and binding.
func (m *management) applyRedis(ctx context.Context, p *releasePlan) (map[string]any, error) {
	spec := p.Provision.Redis
	if spec == nil {
		return nil, invalid("plan_stale", "the reviewed cache plan is incomplete; plan it again")
	}
	cache, err := m.client.GetRedisCache(ctx, spec.Cache)
	created := false
	if notFound(err) {
		cache, err = m.client.CreateRedisCache(ctx, api.CreateRedisCacheRequest{Name: spec.Cache, MemoryMB: spec.MemoryMB})
		created = err == nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]any{"cache": cache.Name, "address": api.ManagedValkeyAddr(cache.Name), "env_key": spec.EnvKey, "cache_created": created}
	for _, binding := range cache.Bindings {
		if binding.App == p.App && binding.Environment == "" {
			out["binding_created"] = false
			out["env_key"] = binding.EnvKey
			return out, nil
		}
	}
	if _, err := m.client.BindRedisCache(ctx, spec.Cache, api.BindRedisCacheRequest{App: p.App, EnvKey: spec.EnvKey}); err != nil {
		return nil, err
	}
	out["binding_created"] = true
	return out, nil
}
