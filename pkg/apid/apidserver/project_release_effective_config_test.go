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
	noIntent := projectReleaseSecretIntentWindow{beforeKnown: true, afterKnown: true}
	worker := compareReleaseEffectiveConfig(identity, window, old, current, json.RawMessage(`{"OPAQUE":"secret:SOURCE"}`), noGroups, noIntent)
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
	masked := compareReleaseEffectiveConfig(identity, window, unchanged, unchanged, nil, noGroups, noIntent)
	if masked.MaskedCount != 1 || masked.ChangedCount != 2 || masked.UnknownCount != 1 || len(masked.Keys) != 4 || masked.Keys[3].Kind != api.ProjectEffectiveConfigMasked ||
		masked.Keys[3].FromOrigin != api.ReleaseDiffAppConfig || masked.Keys[3].ToOrigin != api.ReleaseDiffAppConfig {
		t.Fatalf("masked shared change = %+v", masked)
	}
	if missing := compareReleaseEffectiveConfig(identity, window, nil, current, nil, noGroups, noIntent); missing.Coverage != api.ProjectReleaseImpactUnavailable || len(missing.Keys) != 0 {
		t.Fatalf("missing app snapshot = %+v", missing)
	}
	window.sealed.Before = map[string]bool{"REQUEST_TIMEOUT_MS": true}
	inherited := compareReleaseEffectiveConfig(identity, window, old, current, nil, noGroups, noIntent)
	if inherited.Coverage != api.ProjectReleaseImpactPartial || inherited.UnknownCount != 1 || inherited.ChangedCount != 3 {
		t.Fatalf("inherited sealed value at baseline = %+v", inherited)
	}
	window.sealed.BeforeKnown = false
	unknown := compareReleaseEffectiveConfig(identity, window, old, current, nil, noGroups, noIntent)
	if unknown.Coverage != api.ProjectReleaseImpactPartial || unknown.UnknownCount != 4 {
		t.Fatalf("unrecorded inherited inputs = %+v", unknown)
	}
	window.sealed = noGroups
	groupKeys := map[string]bool{"REQUEST_TIMEOUT_MS": true}
	groups := state.ProjectEnvironmentSealedPresence{Before: groupKeys, After: groupKeys, BeforeKnown: true, AfterKnown: true}
	inherited = compareReleaseEffectiveConfig(identity, window, old, current, nil, groups, noIntent)
	if inherited.Coverage != api.ProjectReleaseImpactPartial || inherited.UnknownCount != 1 || inherited.ChangedCount != 3 {
		t.Fatalf("inherited group key = %+v", inherited)
	}
	masked = compareReleaseEffectiveConfig(identity, window, unchanged, unchanged, nil, groups, noIntent)
	if masked.MaskedCount != 1 || masked.UnknownCount != 1 {
		t.Fatalf("app override of a group key = %+v", masked)
	}
	unknownGroupHistory := state.ProjectEnvironmentSealedPresence{AfterKnown: true}
	unknown = compareReleaseEffectiveConfig(identity, window, old, current, nil, unknownGroupHistory, noIntent)
	if unknown.Coverage != api.ProjectReleaseImpactPartial || unknown.UnknownCount != 4 {
		t.Fatalf("unrecorded group presence = %+v", unknown)
	}
	alias := noIntent
	alias.References = map[string]bool{"REQUEST_TIMEOUT_MS": true}
	aliased := compareReleaseEffectiveConfig(identity, window, old, current, nil, noGroups, alias)
	if aliased.Coverage != api.ProjectReleaseImpactPartial || aliased.UnknownCount != 1 || len(aliased.Keys) != 5 ||
		aliased.Keys[4] != (api.ProjectReleaseEffectiveConfigKey{Key: "REQUEST_TIMEOUT_MS", Kind: api.ProjectEffectiveConfigUnknown}) {
		t.Fatalf("shared value covered by a scoped secret alias = %+v", aliased)
	}
	suppression := noIntent
	suppression.Suppressions = map[string]bool{"OPAQUE": true}
	resolved := compareReleaseEffectiveConfig(identity, window, old, current, json.RawMessage(`{"OPAQUE":"secret:SOURCE"}`), noGroups, suppression)
	if resolved.Coverage != api.ProjectReleaseImpactComplete || resolved.UnknownCount != 0 || resolved.ChangedCount != 4 {
		t.Fatalf("scoped suppression of a deployment secret grant = %+v", resolved)
	}
	suppression.beforeKnown = false
	unrecorded := compareReleaseEffectiveConfig(identity, window, old, current, nil, noGroups, suppression)
	if unrecorded.Coverage != api.ProjectReleaseImpactPartial || unrecorded.UnknownCount != 5 {
		t.Fatalf("unrecorded alias and suppression state = %+v", unrecorded)
	}
	unchangedPlain := &projectReleasePlainConfigWindow{before: before, after: before, sealed: noGroups}
	if stable := compareReleaseEffectiveConfig(identity, unchangedPlain, current, current, nil, noGroups, alias); stable.Coverage != api.ProjectReleaseImpactComplete ||
		len(stable.Keys) != 0 {
		t.Fatalf("known unchanged secret intent = %+v", stable)
	}
	alias.beforeKnown = false
	aliasOnly := compareReleaseEffectiveConfig(identity, unchangedPlain, current, current, nil, noGroups, alias)
	if aliasOnly.Coverage != api.ProjectReleaseImpactPartial || aliasOnly.UnknownCount != len(before) || len(aliasOnly.Keys) != len(before) {
		t.Fatalf("alias changed without edits to the plain snapshots = %+v", aliasOnly)
	}
}

func TestProjectReleaseEffectiveConfigInheritedSecretChanges(t *testing.T) {
	plain := map[string]string{"MODE": "safe"}
	saved := &state.ConfigRevision{}
	own := &state.ConfigRevision{Variables: plain}
	noSecrets := state.ProjectEnvironmentSealedPresence{BeforeKnown: true, AfterKnown: true}
	added := state.ProjectEnvironmentSealedPresence{
		BeforeKnown: true, AfterKnown: true, After: map[string]bool{"MODE": true},
	}
	removed := state.ProjectEnvironmentSealedPresence{
		BeforeKnown: true, AfterKnown: true, Before: map[string]bool{"MODE": true},
	}
	unknown := state.ProjectEnvironmentSealedPresence{AfterKnown: true}
	for _, tc := range []struct {
		name           string
		sealed, groups state.ProjectEnvironmentSealedPresence
		revision       *state.ConfigRevision
		grants         json.RawMessage
		wantUnknown    bool
	}{
		{name: "sealed key added", sealed: added, groups: noSecrets, revision: saved, wantUnknown: true},
		{name: "sealed key removed", sealed: removed, groups: noSecrets, revision: saved, wantUnknown: true},
		{name: "group presence changed across the cutoff", sealed: noSecrets, groups: unknown, revision: saved, wantUnknown: true},
		{name: "known group presence changed", sealed: noSecrets, groups: added, revision: saved, wantUnknown: true},
		{name: "app override masks the inherited change", sealed: added, groups: unknown, revision: own},
		{name: "explicit grants exclude inheritance", sealed: added, groups: unknown, revision: saved, grants: json.RawMessage(`{"OTHER":"secret:OTHER"}`)},
		{name: "sealed source replaced by group", sealed: removed, groups: added, revision: saved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			window := &projectReleasePlainConfigWindow{before: plain, after: plain, sealed: tc.sealed}
			intent := projectReleaseSecretIntentWindow{beforeKnown: true, afterKnown: true}
			got := compareReleaseEffectiveConfig(api.ProjectReleaseEffectiveConfigDiff{}, window, tc.revision, tc.revision, tc.grants, tc.groups, intent)
			if tc.wantUnknown {
				if got.Coverage != api.ProjectReleaseImpactPartial || got.ChangedCount != 0 || got.UnknownCount != 1 ||
					len(got.Keys) != 1 || got.Keys[0] != (api.ProjectReleaseEffectiveConfigKey{Key: "MODE", Kind: api.ProjectEffectiveConfigUnknown}) {
					t.Fatalf("inherited secret change should leave MODE unknown: %+v", got)
				}
			} else if got.Coverage != api.ProjectReleaseImpactComplete || len(got.Keys) != 0 {
				t.Fatalf("stable effective inputs should have complete coverage with no rows: %+v", got)
			}
		})
	}
}

func TestProjectReleaseEffectiveConfigAppSecretChanges(t *testing.T) {
	plain := map[string]string{"MODE": "safe"}
	before := &state.ConfigRevision{Variables: plain}
	after := &state.ConfigRevision{
		Variables: plain, Secrets: map[string]state.ConfigSecretFingerprint{"MODE": {Version: 1}},
	}
	known := state.ProjectEnvironmentSealedPresence{BeforeKnown: true, AfterKnown: true}
	window := &projectReleasePlainConfigWindow{sealed: known}
	intent := projectReleaseSecretIntentWindow{beforeKnown: true, afterKnown: true}
	for _, tc := range []struct {
		name          string
		before, after *state.ConfigRevision
		grants        json.RawMessage
		wantUnknown   bool
	}{
		{name: "app secret added", before: before, after: after, wantUnknown: true},
		{name: "app secret removed", before: after, after: before, wantUnknown: true},
		{name: "app secret unchanged", before: after, after: after},
		{name: "app secret outside grants", before: before, after: after, grants: json.RawMessage(`{"OTHER":"secret:OTHER"}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := compareReleaseEffectiveConfig(api.ProjectReleaseEffectiveConfigDiff{}, window, tc.before, tc.after, tc.grants, known, intent)
			if tc.wantUnknown {
				if got.Coverage != api.ProjectReleaseImpactPartial || got.ChangedCount != 0 || got.UnknownCount != 1 ||
					len(got.Keys) != 1 || got.Keys[0] != (api.ProjectReleaseEffectiveConfigKey{Key: "MODE", Kind: api.ProjectEffectiveConfigUnknown}) {
					t.Fatalf("app secret change should leave MODE unknown: %+v", got)
				}
			} else if got.Coverage != api.ProjectReleaseImpactComplete || len(got.Keys) != 0 {
				t.Fatalf("stable effective inputs should have complete coverage with no rows: %+v", got)
			}
		})
	}
}
