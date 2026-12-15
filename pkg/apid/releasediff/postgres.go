package releasediff

import (
	"maps"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ComparePostgresInputs compares the captured runtime and migration bindings.
func ComparePostgresInputs(fromRuntime, toRuntime *state.DeploymentRuntimeConfig, fromMigration, toMigration state.ReleasePostgresBindings) *api.ReleaseDiffBindings {
	return &api.ReleaseDiffBindings{
		Runtime:   postgresBindings(runtimePostgres(fromRuntime), runtimePostgres(toRuntime)),
		Migration: postgresBindings(fromMigration, toMigration),
	}
}

func postgresBindings(from, to state.ReleasePostgresBindings) api.ReleaseDiffPostgresBindings {
	result := api.ReleaseDiffPostgresBindings{FromKnown: from != nil, ToKnown: to != nil, Items: []api.ReleaseDiffPostgresChange{}}
	keys := make(map[string]bool, len(from)+len(to))
	for key := range from {
		keys[key] = true
	}
	for key := range to {
		keys[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		before, had := from[key]
		after, has := to[key]
		item := api.ReleaseDiffPostgresChange{Key: key, Change: "unknown"}
		if had {
			item.From = postgresRef(before)
		}
		if has {
			item.To = postgresRef(after)
		}
		if result.FromKnown && result.ToKnown {
			switch {
			case !had:
				item.Change = api.ReleaseDiffAdded
			case !has:
				item.Change = api.ReleaseDiffRemoved
			default:
				item.DatabaseChanged = before.DatabaseID != after.DatabaseID
				item.AccessChanged = before.Access != after.Access
				if !item.DatabaseChanged {
					switch {
					case before.BindingID != after.BindingID:
						item.CredentialChange = "replaced"
					case before.CredentialGeneration != after.CredentialGeneration:
						item.CredentialChange = "rotated"
					}
				}
				item.Change = "unchanged"
				if item.DatabaseChanged || item.AccessChanged || item.CredentialChange != "" || before.DatabaseName != after.DatabaseName {
					item.Change = api.ReleaseDiffChanged
				}
			}
		}
		result.Items = append(result.Items, item)
	}
	return result
}

func postgresRef(binding state.ReleasePostgresBinding) *api.ReleaseDiffPostgresRef {
	return &api.ReleaseDiffPostgresRef{DatabaseID: binding.DatabaseID, DatabaseName: binding.DatabaseName, Access: binding.Access}
}

func runtimePostgres(config *state.DeploymentRuntimeConfig) state.ReleasePostgresBindings {
	if config == nil {
		return nil
	}
	return config.Postgres
}
