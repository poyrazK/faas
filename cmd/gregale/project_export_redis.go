package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// exportRedisImage is the image an exported cache service runs. The Compose
// importer provides a valkey (or redis) service as a managed cache again.
const exportRedisImage = "valkey/valkey:8"

// redisCacheLister is the optional read project export uses for caches; a
// client without it exports no cache services.
type redisCacheLister interface {
	ListRedisCaches(ctx context.Context) (api.ListRedisCachesResponse, error)
}

// exportRedisCaches adds a service for each Redis cache bound to the
// project's apps in production, and points each bound app's variable at it.
// The export dropped them: the file had REDIS_URL as an unset reference and
// no cache to run (prod hunt 2026-12-05). It returns notes for the operator.
func exportRedisCaches(ctx context.Context, client projectExportClient, project string, workloads []api.ProjectWorkloadResponse, services map[string]composeService) []string {
	lister, ok := client.(redisCacheLister)
	if !ok {
		return nil
	}
	list, err := lister.ListRedisCaches(ctx)
	if isNotFound(err) || problemStatus(err) == http.StatusForbidden {
		return nil // an older apid, or a key that cannot read caches
	}
	if err != nil {
		return []string{fmt.Sprintf("Redis caches not exported: %v", err)}
	}
	serviceOf := make(map[string]string, len(workloads))
	for _, workload := range workloads {
		name := workload.WorkloadName
		if name == "" {
			name = workload.Slug
		}
		serviceOf[workload.Slug] = name
	}
	var notes []string
	for _, cache := range list.Caches {
		var bound []api.RedisCacheBindingInfo
		for _, binding := range cache.Bindings {
			if _, member := serviceOf[binding.App]; member && binding.Environment == "" && binding.EnvKey != "" {
				bound = append(bound, binding)
			}
		}
		if len(bound) == 0 {
			continue
		}
		name := exportRedisServiceName(project, cache.Name, services)
		services[name] = exportRedisService(cache)
		for _, binding := range bound {
			consumer := services[serviceOf[binding.App]]
			if consumer.Environment == nil {
				consumer.Environment = map[string]string{}
			}
			consumer.Environment[binding.EnvKey] = "redis://" + name + ":" + strconv.Itoa(api.ManagedValkeyPort)
			if !slices.Contains(consumer.DependsOn, name) {
				consumer.DependsOn = append(consumer.DependsOn, name)
			}
			services[serviceOf[binding.App]] = consumer
		}
		notes = append(notes, fmt.Sprintf("Redis cache %s exported as service %s without its data", cache.Name, name))
	}
	return notes
}

// exportRedisServiceName names a cache's service: a Compose-provided cache
// (<project>-<service>) gets its service name back; any name another
// service already has keeps the full cache name, and a name that is still
// taken gets a numeric suffix, so one cache never replaces another's service.
func exportRedisServiceName(project, cache string, services map[string]composeService) string {
	if name, ok := strings.CutPrefix(cache, project+"-"); ok && name != "" {
		if _, taken := services[name]; !taken {
			return name
		}
	}
	name := cache
	for n := 2; ; n++ {
		if _, taken := services[name]; !taken {
			return name
		}
		name = cache + "-" + strconv.Itoa(n)
	}
}

// exportRedisService runs the cache's size and eviction policy.
func exportRedisService(cache api.RedisCache) composeService {
	command := []string{"valkey-server"}
	if cache.MemoryMB > 0 {
		command = append(command, "--maxmemory", strconv.Itoa(cache.MemoryMB)+"mb")
	}
	if cache.EvictionPolicy != "" {
		command = append(command, "--maxmemory-policy", cache.EvictionPolicy)
	}
	return composeService{
		Image:   exportRedisImage,
		Command: command,
		Expose:  []string{strconv.Itoa(api.ManagedValkeyPort)},
	}
}
