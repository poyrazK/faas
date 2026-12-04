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

type releaseInheritedSecrets struct {
	sealed, groups           map[string]bool
	sealedKnown, groupsKnown bool
}

func (secrets releaseInheritedSecrets) presence(key string, plain resolvedReleasePlainInput) (present, unknown bool) {
	if plain.origin == api.ReleaseDiffAppConfig {
		return false, false
	}
	present = secrets.sealedKnown && secrets.sealed[key] || secrets.groupsKnown && secrets.groups[key]
	return present, !present && (!secrets.sealedKnown || !secrets.groupsKnown)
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
	// Secret presence can change the effective input while both plain snapshots
	// stay the same. The boolean records shared edits that an override can mask.
	keys := make(map[string]bool, len(window.before)+len(before.Variables))
	for _, inputs := range []map[string]string{window.before, window.after, before.Variables, after.Variables} {
		for key := range inputs {
			keys[key] = false
		}
	}
	for _, change := range window.changes {
		keys[change.Key] = true
	}
	inheritedBefore := releaseInheritedSecrets{
		sealed: window.sealed.Before, groups: groups.Before,
		sealedKnown: window.sealed.BeforeKnown, groupsKnown: groups.BeforeKnown,
	}
	inheritedAfter := releaseInheritedSecrets{
		sealed: window.sealed.After, groups: groups.After,
		sealedKnown: window.sealed.AfterKnown, groupsKnown: groups.AfterKnown,
	}
	diff.Coverage = api.ProjectReleaseImpactComplete
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		from := resolveReleasePlainInput(key, window.before, before.Variables)
		to := resolveReleasePlainInput(key, window.after, after.Variables)
		var beforeSealed, afterSealed, beforeUnknown, afterUnknown bool
		if len(refs) == 0 {
			beforeSealed, beforeUnknown = inheritedBefore.presence(key, from)
			afterSealed, afterUnknown = inheritedAfter.presence(key, to)
		}
		beforeAppSecret := intent.mayDeliverSecret(key, intent.beforeKnown, refs, before)
		afterAppSecret := intent.mayDeliverSecret(key, intent.afterKnown, refs, after)
		if !keys[key] && from == to && intent.beforeKnown && intent.afterKnown &&
			!beforeUnknown && !afterUnknown && beforeSealed == afterSealed && beforeAppSecret == afterAppSecret {
			continue
		}
		row := api.ProjectReleaseEffectiveConfigKey{Key: key}
		if beforeSealed || afterSealed || beforeUnknown || afterUnknown || beforeAppSecret || afterAppSecret {
			row.Kind = api.ProjectEffectiveConfigUnknown
			diff.UnknownCount++
			diff.Coverage = api.ProjectReleaseImpactPartial
		} else {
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
