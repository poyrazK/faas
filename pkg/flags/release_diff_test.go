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

func TestCompareReleasedFlagsIgnoresDirectTargetingOrder(t *testing.T) {
	config := func() Config {
		return Config{Flags: []Flag{{Key: "checkout", Enabled: true, Default: false, Rules: []Rule{
			{ID: "pilot", Value: true, Customers: []string{"first-tenant", "second-tenant"}, Subjects: []string{"alice", "bob"},
				Attributes: []Condition{
					{Attribute: "app.role", Op: OpIn, Values: []string{"editor", "owner"}},
					{Attribute: "app.role", Op: OpIn, Values: []string{"editor", "member"}},
					{Attribute: "app.tier", Op: OpNotIn, Values: []string{"free"}},
				}},
			{ID: "fallback", Value: false, Customers: []string{"first-tenant"}},
		}}}}
	}
	before := config()
	for _, tc := range []struct {
		name   string
		update func([]Rule)
		fields []string
	}{
		{name: "customers", update: func(rules []Rule) { slices.Reverse(rules[0].Customers) }},
		{name: "subjects", update: func(rules []Rule) { slices.Reverse(rules[0].Subjects) }},
		{name: "conditions", update: func(rules []Rule) { slices.Reverse(rules[0].Attributes) }},
		{name: "condition values", update: func(rules []Rule) { slices.Reverse(rules[0].Attributes[0].Values) }},
		{name: "condition value replaced", update: func(rules []Rule) { rules[0].Attributes[0].Values[0] = "viewer" }, fields: []string{"targeting"}},
		{name: "rule precedence", update: func(rules []Rule) { slices.Reverse(rules) }, fields: []string{"rules"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := config()
			tc.update(after.Flags[0].Rules)
			if err := Validate(after); err != nil {
				t.Fatal(err)
			}
			var out api.ReleaseDiffFeatureFlags
			CompareReleasedFlags(&before, &after, &out)
			if tc.fields == nil {
				if out.ChangeCount != 0 {
					t.Fatalf("order-only edit produced a flag change: %+v", out)
				}
			} else if out.ChangeCount != 1 || !slices.Equal(out.Changes[0].ChangedFields, tc.fields) {
				t.Fatalf("expected change in %v: %+v", tc.fields, out)
			}
		})
	}
}

func TestCompareReleasedFlagsAttributesExperimentAllocation(t *testing.T) {
	fullRollout := 10000
	experiment := func(key, layer string) Flag {
		return Flag{Key: key, Type: "variant", Default: "control", Enabled: true,
			Variants: []FlagVariant{{Key: "control", Weight: 5000}, {Key: "treatment", Weight: 5000}},
			Rules: []Rule{{ID: "experiment", Rollout: &fullRollout, Experiment: &RuleExperiment{
				Key: key + "-experiment", Unit: ExperimentUnitCustomer, Control: "control", Layer: layer, From: 0, To: 5000,
			}}},
		}
	}
	before := Config{Flags: []Flag{experiment("checkout", "checkout-layer"), experiment("search", "search-layer"), {Key: "banner", Default: true}},
		Layers: []Layer{{Key: "checkout-layer", Seed: "checkout-seed"}, {Key: "search-layer", Seed: "search-seed"}}}
	before.Flags[1].Rules[0].Experiment.To = 10000
	for _, tc := range []struct {
		name   string
		update func(*Config)
		keys   []string
	}{
		{name: "one layer changes", update: func(config *Config) { config.Layers[0].Seed = "new-checkout-seed" }, keys: []string{"checkout"}},
		{name: "full layer changes seed", update: func(config *Config) { config.Layers[1].Seed = "new-search-seed" }},
		{name: "holdout changes", update: func(config *Config) { config.Holdout = &Holdout{Seed: "holdout-seed", BasisPoints: 1000} }, keys: []string{"checkout", "search"}},
		{name: "disabled holdout", update: func(config *Config) { config.Holdout = &Holdout{Seed: "holdout-seed"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := before
			after.Layers = slices.Clone(before.Layers)
			tc.update(&after)
			if err := Validate(after); err != nil {
				t.Fatal(err)
			}
			var out api.ReleaseDiffFeatureFlags
			CompareReleasedFlags(&before, &after, &out)
			if out.Status != api.ReleaseDiffFeatureFlagsComplete || !out.EnvironmentSettingsChanged || out.ChangeCount != len(tc.keys) {
				t.Fatalf("expected allocation changes for %v: %+v", tc.keys, out)
			}
			for i, key := range tc.keys {
				change := out.Changes[i]
				if change.Key != key || !slices.Equal(change.ChangedFields, []string{"allocation"}) {
					t.Fatalf("expected allocation change for %s: %+v", key, change)
				}
			}
		})
	}
}
