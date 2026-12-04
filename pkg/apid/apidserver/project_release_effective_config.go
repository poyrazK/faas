package apidserver

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectReleasePlainConfigWindow struct {
	before, after map[string]string
	changes       []api.ProjectReleaseEnvironmentConfigChange
	environment   state.ProjectEnvironment
	sealed        state.ProjectEnvironmentSealedPresence
}

type resolvedReleasePlainInput struct {
	value  string
	origin api.ReleaseDiffConfigOrigin
}

type projectReleaseSecretIntentWindow struct {
	state.ProjectReleaseSecretIntent
	beforeKnown, afterKnown bool
}

func (intent projectReleaseSecretIntentWindow) mayDeliverSecret(key string, known bool, grants map[string]json.RawMessage, revision *state.ConfigRevision) bool {
	if !known || intent.References[key] {
		return true
	}
	if intent.Suppressions[key] {
		return false
	}
	if len(grants) != 0 {
		_, selected := grants[key]
		return selected
	}
	_, saved := revision.Secrets[key]
	return saved
}

func resolveReleasePlainInput(key string, shared, own map[string]string) resolvedReleasePlainInput {
	if value, exists := own[key]; exists {
		return resolvedReleasePlainInput{value: value, origin: api.ReleaseDiffAppConfig}
	}
	if value, exists := shared[key]; exists {
		return resolvedReleasePlainInput{value: value, origin: api.ReleaseDiffProjectEnvironmentConfig}
	}
	return resolvedReleasePlainInput{}
}

func compareReleaseEffectiveConfig(diff api.ProjectReleaseEffectiveConfigDiff, window *projectReleasePlainConfigWindow,
	before, after *state.ConfigRevision, secretOverrides json.RawMessage, groups state.ProjectEnvironmentSealedPresence,
	intent projectReleaseSecretIntentWindow,
) api.ProjectReleaseEffectiveConfigDiff {
	if window == nil || before == nil || after == nil {
		return diff
	}
	var refs map[string]json.RawMessage
	if len(secretOverrides) != 0 && json.Unmarshal(secretOverrides, &refs) != nil {
		return diff
	}
	// Compare only keys with saved plain edits. The bool identifies the shared
	// changes for which an unchanged override may explain the outcome.
	keys := make(map[string]bool, len(window.changes))
	for _, change := range window.changes {
		keys[change.Key] = true
	}
	for _, change := range api.ComparePlainVariableKeys(before.Variables, after.Variables) {
		if _, exists := keys[change.Key]; !exists {
			keys[change.Key] = false
		}
	}
	diff.Coverage = api.ProjectReleaseImpactComplete
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		row := api.ProjectReleaseEffectiveConfigKey{Key: key}
		_, ownBefore := before.Variables[key]
		_, ownAfter := after.Variables[key]
		inheritedOpaque := len(refs) == 0 &&
			(!ownBefore && (!window.sealed.BeforeKnown || !groups.BeforeKnown || window.sealed.Before[key] || groups.Before[key]) ||
				!ownAfter && (!window.sealed.AfterKnown || !groups.AfterKnown || window.sealed.After[key] || groups.After[key]))
		if inheritedOpaque || intent.mayDeliverSecret(key, intent.beforeKnown, refs, before) ||
			intent.mayDeliverSecret(key, intent.afterKnown, refs, after) {
			row.Kind = api.ProjectEffectiveConfigUnknown
			diff.UnknownCount++
			diff.Coverage = api.ProjectReleaseImpactPartial
		} else {
			from := resolveReleasePlainInput(key, window.before, before.Variables)
			to := resolveReleasePlainInput(key, window.after, after.Variables)
			row.FromOrigin, row.ToOrigin = from.origin, to.origin
			switch {
			case from.origin == "" && to.origin != "":
				row.Kind = api.ProjectEffectiveConfigAdded
				diff.ChangedCount++
			case from.origin != "" && to.origin == "":
				row.Kind = api.ProjectEffectiveConfigRemoved
				diff.ChangedCount++
			case from.value != to.value:
				row.Kind = api.ProjectEffectiveConfigChanged
				diff.ChangedCount++
			case from.origin != to.origin:
				row.Kind = api.ProjectEffectiveConfigSourceChanged
				diff.SourceChangeCount++
			case keys[key] && from.origin == api.ReleaseDiffAppConfig:
				row.Kind = api.ProjectEffectiveConfigMasked
				diff.MaskedCount++
			default:
				continue
			}
		}
		if len(diff.Keys) < projectReleaseWorkloadConfigMaxKeys {
			diff.Keys = append(diff.Keys, row)
		}
	}
	return diff
}
