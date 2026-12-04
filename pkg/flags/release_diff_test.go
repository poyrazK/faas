package flags

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCompareReleasedFlagsReportsRolloutAndRedactsTargeting(t *testing.T) {
	start, end := 1000, 5000
	before := Config{Flags: []Flag{
		{Key: "legacy", Default: true},
		{Key: "checkout", Seed: "private-seed", Enabled: true, Default: false, Rules: []Rule{{
			ID: "private-rule", Subjects: []string{"private-old-subject"}, Rollout: &start, Value: true,
		}}},
	}}
	after := Config{Flags: []Flag{
		{Key: "checkout", Seed: "private-seed", Enabled: true, Default: true, Rules: []Rule{{
			ID: "private-rule", Subjects: []string{"private-new-subject"}, Rollout: &end, Value: true,
		}}},
		{Key: "new-route", Default: false},
	}}
	var out api.ReleaseDiffFeatureFlags
	CompareReleasedFlags(&before, &after, &out)
	if out.Status != api.ReleaseDiffFeatureFlagsComplete || out.ChangeCount != 3 ||
		out.Changes[1].Change != api.ReleaseDiffRemoved || out.Changes[2].Change != api.ReleaseDiffAdded {
		t.Fatalf("flag diff = %+v", out)
	}
	checkout := out.Changes[0]
	wantRollout := api.ReleaseDiffFlagRollout{BaselineRule: 1, TargetRule: 1, BaselineBasisPoints: 1000, TargetBasisPoints: 5000}
	if checkout.Key != "checkout" || !slices.Equal(checkout.ChangedFields, []string{"default", "rollout", "targeting"}) ||
		!slices.Equal(checkout.Rollouts, []api.ReleaseDiffFlagRollout{wantRollout}) {
		t.Fatalf("checkout diff = %+v", checkout)
	}
	wire, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"private-seed", "private-rule", "private-old-subject", "private-new-subject"} {
		if strings.Contains(string(wire), label) {
			t.Fatalf("flag diff leaked %s in %s", label, wire)
		}
	}
	if !strings.Contains(string(wire), `"boolean_default":false`) {
		t.Fatalf("flag diff dropped a false default: %s", wire)
	}
}

func TestCompareReleasedFlagsReportsGroupChangesWithoutValues(t *testing.T) {
	flag := Flag{Key: "checkout", Enabled: true, Default: false, Rules: []Rule{{ID: "matched", Group: "pilots", Value: true}}}
	before := Config{Flags: []Flag{flag}, Groups: map[string][]string{"pilots": {"keep", "old"}}}
	reordered := Config{Flags: []Flag{flag}, Groups: map[string][]string{"pilots": {"old", "keep"}}}
	after := Config{Flags: []Flag{flag}, Groups: map[string][]string{"pilots": {"new", "keep"}}}
	var untouched, reorderedDiff, changed api.ReleaseDiffFeatureFlags
	CompareReleasedFlags(&before, &before, &untouched)
	CompareReleasedFlags(&before, &reordered, &reorderedDiff)
	CompareReleasedFlags(&before, &after, &changed)
	if untouched.ChangeCount != 0 || untouched.EnvironmentSettingsChanged || reorderedDiff.ChangeCount != 0 ||
		reorderedDiff.EnvironmentSettingsChanged || !changed.EnvironmentSettingsChanged ||
		changed.ChangeCount != 1 || !slices.Equal(changed.Changes[0].ChangedFields, []string{"targeting"}) {
		t.Fatalf("unchanged = %+v, reordered = %+v, changed = %+v", untouched, reorderedDiff, changed)
	}
}
