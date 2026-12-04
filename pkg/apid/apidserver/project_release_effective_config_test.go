package apidserver

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseEffectiveConfigComparison(t *testing.T) {
	before := map[string]string{"REQUEST_TIMEOUT_MS": "1000", "MODE": "safe", "OLD_KEY": "old", "OPAQUE": "one"}
	after := map[string]string{"REQUEST_TIMEOUT_MS": "2000", "MODE": "safe", "NEW_KEY": "new", "OPAQUE": "two"}
	window := &projectReleasePlainConfigWindow{before: before, after: after, changes: api.ComparePlainVariableKeys(before, after),
		sealed: state.ProjectEnvironmentSealedPresence{BeforeKnown: true, AfterKnown: true}}
	identity := api.ProjectReleaseEffectiveConfigDiff{AppSlug: "worker", Coverage: api.ProjectReleaseImpactUnavailable,
		Keys: []api.ProjectReleaseEffectiveConfigKey{}}
	old := &state.ConfigRevision{Variables: map[string]string{"MODE": "safe"}}
	current := &state.ConfigRevision{}
	noGroups := state.ProjectEnvironmentSealedPresence{BeforeKnown: true, AfterKnown: true}
	worker := compareReleaseEffectiveConfig(identity, window, old, current, json.RawMessage(`{"OPAQUE":"secret:SOURCE"}`), noGroups)
	if worker.Coverage != api.ProjectReleaseImpactPartial || worker.ChangedCount != 3 || worker.SourceChangeCount != 1 || worker.UnknownCount != 1 || worker.MaskedCount != 0 {
		t.Fatalf("workload comparison = %+v", worker)
	}
	byKey := map[string]api.ProjectReleaseEffectiveConfigKey{}
	for _, row := range worker.Keys {
		byKey[row.Key] = row
	}
	if changed := byKey["REQUEST_TIMEOUT_MS"]; changed.Kind != api.ProjectEffectiveConfigChanged ||
		changed.FromOrigin != api.ReleaseDiffProjectEnvironmentConfig || changed.ToOrigin != api.ReleaseDiffProjectEnvironmentConfig {
		t.Fatalf("shared change = %+v", changed)
	}
	if source := byKey["MODE"]; source.Kind != api.ProjectEffectiveConfigSourceChanged ||
		source.FromOrigin != api.ReleaseDiffAppConfig || source.ToOrigin != api.ReleaseDiffProjectEnvironmentConfig {
		t.Fatalf("equal input with a new source = %+v", source)
	}
	if byKey["NEW_KEY"].Kind != api.ProjectEffectiveConfigAdded || byKey["OLD_KEY"].Kind != api.ProjectEffectiveConfigRemoved ||
		byKey["OPAQUE"].Kind != api.ProjectEffectiveConfigUnknown || byKey["OPAQUE"].ToOrigin != "" {
		t.Fatalf("added, removed and opaque keys = %+v", byKey)
	}
	unchanged := &state.ConfigRevision{Variables: map[string]string{"REQUEST_TIMEOUT_MS": "500"},
		Secrets: map[string]state.ConfigSecretFingerprint{"OPAQUE": {Version: 1}}}
	masked := compareReleaseEffectiveConfig(identity, window, unchanged, unchanged, nil, noGroups)
	if masked.MaskedCount != 1 || masked.ChangedCount != 2 || masked.UnknownCount != 1 || len(masked.Keys) != 4 || masked.Keys[3].Kind != api.ProjectEffectiveConfigMasked ||
		masked.Keys[3].FromOrigin != api.ReleaseDiffAppConfig || masked.Keys[3].ToOrigin != api.ReleaseDiffAppConfig {
		t.Fatalf("masked shared change = %+v", masked)
	}
	if missing := compareReleaseEffectiveConfig(identity, window, nil, current, nil, noGroups); missing.Coverage != api.ProjectReleaseImpactUnavailable || len(missing.Keys) != 0 {
		t.Fatalf("missing app snapshot = %+v", missing)
	}
	window.sealed.Before = map[string]bool{"REQUEST_TIMEOUT_MS": true}
	inherited := compareReleaseEffectiveConfig(identity, window, old, current, nil, noGroups)
	if inherited.Coverage != api.ProjectReleaseImpactPartial || inherited.UnknownCount != 1 || inherited.ChangedCount != 3 {
		t.Fatalf("inherited sealed value at baseline = %+v", inherited)
	}
	window.sealed.BeforeKnown = false
	unknown := compareReleaseEffectiveConfig(identity, window, old, current, nil, noGroups)
	if unknown.Coverage != api.ProjectReleaseImpactPartial || unknown.UnknownCount != 4 {
		t.Fatalf("unrecorded inherited inputs = %+v", unknown)
	}
	window.sealed = noGroups
	groupKeys := map[string]bool{"REQUEST_TIMEOUT_MS": true}
	groups := state.ProjectEnvironmentSealedPresence{Before: groupKeys, After: groupKeys, BeforeKnown: true, AfterKnown: true}
	inherited = compareReleaseEffectiveConfig(identity, window, old, current, nil, groups)
	if inherited.Coverage != api.ProjectReleaseImpactPartial || inherited.UnknownCount != 1 || inherited.ChangedCount != 3 {
		t.Fatalf("inherited group key = %+v", inherited)
	}
	masked = compareReleaseEffectiveConfig(identity, window, unchanged, unchanged, nil, groups)
	if masked.MaskedCount != 1 || masked.UnknownCount != 1 {
		t.Fatalf("app override of a group key = %+v", masked)
	}
	unknownGroupHistory := state.ProjectEnvironmentSealedPresence{AfterKnown: true}
	unknown = compareReleaseEffectiveConfig(identity, window, old, current, nil, unknownGroupHistory)
	if unknown.Coverage != api.ProjectReleaseImpactPartial || unknown.UnknownCount != 4 {
		t.Fatalf("unrecorded group presence = %+v", unknown)
	}
}
