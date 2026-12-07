package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// A project's Redis caches are separate resources bound to its apps; project
// get and environment delete never named them (prod hunt 2026-12-05), so a
// reader could not tell the project used one, or that it outlives an
// environment.

// projectRedisCacheLine is one cache bound to apps of a project.
type projectRedisCacheLine struct {
	Name  string
	Bound []string // "app" or "app (environment)"
}

// projectRedisCaches lists the caches bound to any of apps, optionally only
// bindings that serve environment ("" for every environment). A failed read
// lists none: the caches are an addition to the project view.
func projectRedisCaches(ctx context.Context, client *Client, apps map[string]bool, environment string) []projectRedisCacheLine {
	if len(apps) == 0 {
		return nil
	}
	list, err := client.ListRedisCaches(ctx)
	if err != nil {
		return nil
	}
	var out []projectRedisCacheLine
	for _, cache := range list.Caches {
		var bound []string
		for _, binding := range cache.Bindings {
			if !apps[binding.App] {
				continue
			}
			if environment != "" && binding.Environment != environment {
				continue
			}
			label := binding.App
			if binding.Environment != "" {
				label += " (" + binding.Environment + ")"
			}
			bound = append(bound, label)
		}
		if len(bound) > 0 {
			sort.Strings(bound)
			out = append(out, projectRedisCacheLine{Name: cache.Name, Bound: bound})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// printProjectRedisCaches writes the project view's "Redis caches:" lines.
func printProjectRedisCaches(w io.Writer, caches []projectRedisCacheLine) {
	if len(caches) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "  Redis caches:")
	for _, cache := range caches {
		_, _ = fmt.Fprintf(w, "    %s (%s), bound to %s\n", cache.Name, api.ManagedValkeyAddr(cache.Name), strings.Join(cache.Bound, ", "))
	}
}

// environmentRedisCaches lists the caches bound to the project's apps for
// environment: deleting the environment removes those bindings.
func environmentRedisCaches(client *Client, project, environment string) []projectRedisCacheLine {
	ctx := context.Background()
	got, err := client.GetProject(ctx, project)
	if err != nil {
		return nil
	}
	return projectRedisCaches(ctx, client, projectWorkloadApps(got.Workloads), environment)
}

// projectWorkloadApps is the set of a project's workload apps.
func projectWorkloadApps(workloads []api.ProjectWorkloadResponse) map[string]bool {
	apps := make(map[string]bool, len(workloads))
	for _, workload := range workloads {
		apps[workload.Slug] = true
	}
	return apps
}
