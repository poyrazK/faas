package gregalemanifest

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

// CacheDependency binds a managed Redis cache to an app at deploy
// (ADR-20261116192126 amendment 3). The deploy binds it after the app exists
// and before the upload, so a new app's first deployment already has its
// connection URL. A missing cache fails the deploy unless Create is set.
type CacheDependency struct {
	Cache string `yaml:"cache"`
	// App limits the entry to one app of a multi-app manifest; empty means
	// the app being deployed.
	App string `yaml:"app,omitempty"`
	// EnvironmentKey is the variable that gets the cache's URL; default
	// REDIS_URL.
	EnvironmentKey string `yaml:"env,omitempty"`
	// Create makes a deploy create the cache when none with this name
	// exists. It applies only at creation: a cache whose settings differ
	// is left as it is and the deploy prints the resize to run.
	Create *CacheCreate `yaml:"create,omitempty"`
}

// CacheCreate is the cache a deploy creates. Unset fields take the
// defaults of `gregale redis create`. `create: true` is an empty object.
type CacheCreate struct {
	MemoryMB       int    `yaml:"memory,omitempty"`
	EvictionPolicy string `yaml:"eviction_policy,omitempty"`
	IdleTimeoutS   int    `yaml:"idle_timeout,omitempty"`
}

// UnmarshalYAML accepts true or an object, like a database's create.
func (c *CacheCreate) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var enabled bool
		if err := node.Decode(&enabled); err != nil || !enabled {
			return fmt.Errorf("cache create must be true or an object with memory, eviction_policy or idle_timeout")
		}
		*c = CacheCreate{}
		return nil
	}
	if err := checkCreateKeys(node, "cache create", "memory", "eviction_policy", "idle_timeout"); err != nil {
		return err
	}
	type plain CacheCreate
	var raw plain
	if err := node.Decode(&raw); err != nil {
		return fmt.Errorf("cache create: %w", err)
	}
	*c = CacheCreate(raw)
	return nil
}

// MarshalYAML writes the defaults as `create: true`.
func (c CacheCreate) MarshalYAML() (any, error) {
	if c == (CacheCreate{}) {
		return true, nil
	}
	type plain CacheCreate
	return plain(c), nil
}

// Request is the create request for the cache.
func (c CacheCreate) Request(name string) api.CreateRedisCacheRequest {
	return api.CreateRedisCacheRequest{Name: strings.TrimSpace(name), MemoryMB: c.MemoryMB,
		EvictionPolicy: strings.TrimSpace(c.EvictionPolicy), IdleTimeoutS: c.IdleTimeoutS}
}

// EffectiveEnvironmentKey is the variable the binding sets.
func (d CacheDependency) EffectiveEnvironmentKey() string {
	if key := strings.TrimSpace(d.EnvironmentKey); key != "" {
		return key
	}
	return api.ManagedValkeyDefaultBindingEnv
}

// CachesFor returns the entries that apply to app slug.
func (m *Manifest) CachesFor(slug string) []CacheDependency {
	if m == nil {
		return nil
	}
	var out []CacheDependency
	for _, dependency := range m.Caches {
		if dependency.App == "" || dependency.App == slug {
			out = append(out, dependency)
		}
	}
	return out
}

// validateCaches checks what the manifest can know; the API checks the
// plan's cache count and memory ceiling at deploy time.
func (m *Manifest) validateCaches() error {
	created := map[string]struct{}{}
	for i, dependency := range m.Caches {
		name := strings.TrimSpace(dependency.Cache)
		if !api.ValidAppSlug(name) {
			return fmt.Errorf("caches[%d]: cache %q must be a cache name such as sessions", i, dependency.Cache)
		}
		if dependency.App != "" && !isDNSSafeSlug(dependency.App) {
			return fmt.Errorf("caches[%d]: app %q must match [a-z0-9-]+", i, dependency.App)
		}
		if problem := api.ValidateManagedValkeyBindingEnvKey(dependency.EffectiveEnvironmentKey()); problem != nil {
			return fmt.Errorf("caches[%d]: env: %s", i, problem.Detail)
		}
		// An entry without app: applies to every app, so it overlaps each
		// named one.
		for _, earlier := range m.Caches[:i] {
			if earlier.App != "" && dependency.App != "" && earlier.App != dependency.App {
				continue
			}
			if strings.TrimSpace(earlier.Cache) == name {
				return fmt.Errorf("caches[%d]: cache %q is listed twice for one app; an app binds a cache under one variable", i, name)
			}
			if earlier.EffectiveEnvironmentKey() == dependency.EffectiveEnvironmentKey() {
				return fmt.Errorf("caches[%d]: another cache already sets %s on this app", i, dependency.EffectiveEnvironmentKey())
			}
		}
		if dependency.Create == nil {
			continue
		}
		if err := validateCacheCreate(*dependency.Create); err != nil {
			return fmt.Errorf("caches[%d]: create: %w", i, err)
		}
		if _, again := created[name]; again {
			return fmt.Errorf("caches[%d]: create: declare create once per cache (%q)", i, name)
		}
		created[name] = struct{}{}
	}
	return nil
}

func validateCacheCreate(create CacheCreate) error {
	if memory := create.MemoryMB; memory != 0 && (memory < api.ManagedValkeyMinMemoryMB || memory > api.ManagedValkeyMaxMemoryMB || memory%api.ManagedValkeyMemoryStepMB != 0) {
		return fmt.Errorf("memory %d MB must be a multiple of %d from %d to %d", memory,
			api.ManagedValkeyMemoryStepMB, api.ManagedValkeyMinMemoryMB, api.ManagedValkeyMaxMemoryMB)
	}
	if policy := strings.TrimSpace(create.EvictionPolicy); policy != "" {
		if problem := api.ValidateManagedValkeyEvictionPolicy(policy); problem != nil {
			return fmt.Errorf("eviction_policy: %s", problem.Detail)
		}
	}
	if create.IdleTimeoutS != 0 {
		if problem := api.ValidateManagedValkeyIdleTimeout(create.IdleTimeoutS); problem != nil {
			return fmt.Errorf("idle_timeout: %s", problem.Detail)
		}
	}
	return nil
}
