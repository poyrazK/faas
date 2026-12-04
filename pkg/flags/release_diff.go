package flags

import (
	"maps"
	"reflect"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// CompareReleasedFlags compares declared behavior settings. It projects only
// boolean defaults and configured percentages from the captured bundles.
func CompareReleasedFlags(before, after *Config, out *api.ReleaseDiffFeatureFlags) {
	left, right := releaseFlagIndex(before), releaseFlagIndex(after)
	keys := slices.Collect(maps.Keys(left))
	for key := range right {
		if _, exists := left[key]; !exists {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	out.Status = api.ReleaseDiffFeatureFlagsComplete
	out.EnvironmentSettingsChanged = !maps.EqualFunc(before.Groups, after.Groups, sameReleaseFlagGroup) ||
		!reflect.DeepEqual(before.Holdout, after.Holdout) || !slices.EqualFunc(before.Layers, after.Layers, reflectEqual[Layer])
	for _, key := range keys {
		old, hasOld := left[key]
		next, hasNext := right[key]
		change := api.ReleaseDiffFeatureFlagChange{Key: key}
		switch {
		case !hasOld:
			change.Change, change.After = api.ReleaseDiffAdded, releaseFlagSummary(next)
		case !hasNext:
			change.Change, change.Before = api.ReleaseDiffRemoved, releaseFlagSummary(old)
		default:
			change.ChangedFields, change.Rollouts = releaseFlagChanges(old, next, before, after)
			if len(change.ChangedFields) == 0 {
				continue
			}
			change.Change = api.ReleaseDiffChanged
			change.Before, change.After = releaseFlagSummary(old), releaseFlagSummary(next)
		}
		out.ChangeCount++
		if len(out.Changes) < api.ReleaseDiffFeatureFlagChangesMax {
			out.Changes = append(out.Changes, change)
		}
	}
	out.Truncated = out.ChangeCount > len(out.Changes)
}

func releaseFlagIndex(config *Config) map[string]Flag {
	out := make(map[string]Flag, len(config.Flags))
	for _, flag := range config.Flags {
		out[flag.Key] = flag
	}
	return out
}

func releaseFlagSummary(flag Flag) *api.ReleaseDiffFeatureFlag {
	out := &api.ReleaseDiffFeatureFlag{Type: flagType(flag), Enabled: flag.Enabled, Killed: flag.Killed}
	if value, ok := flag.Default.(bool); ok && out.Type == "boolean" {
		out.BooleanDefault = &value
	}
	return out
}

func releaseFlagChanges(before, after Flag, baseConfig, targetConfig *Config) ([]string, []api.ReleaseDiffFlagRollout) {
	baselineRules := make(map[string]int, len(before.Rules))
	for i, rule := range before.Rules {
		baselineRules[rule.ID] = i
	}
	rulesChanged, targetingChanged := len(before.Rules) != len(after.Rules), false
	var rollouts []api.ReleaseDiffFlagRollout
	for i, next := range after.Rules {
		pos, found := baselineRules[next.ID]
		if !found {
			rulesChanged = true
			continue
		}
		old := before.Rules[pos]
		if old.Group != next.Group || !slices.Equal(old.Customers, next.Customers) || !slices.Equal(old.Subjects, next.Subjects) ||
			!slices.EqualFunc(old.Attributes, next.Attributes, reflectEqual[Condition]) ||
			!sameReleaseFlagGroup(baseConfig.Groups[old.Group], targetConfig.Groups[next.Group]) {
			targetingChanged = true
		}
		a, b := flagRolloutBasisPoints(old), flagRolloutBasisPoints(next)
		if a != b {
			rollouts = append(rollouts, api.ReleaseDiffFlagRollout{
				BaselineRule: pos + 1, TargetRule: i + 1, BaselineBasisPoints: a, TargetBasisPoints: b,
			})
		}
		if pos != i || old.RolloutUnit != next.RolloutUnit || !reflect.DeepEqual(old.Value, next.Value) ||
			!reflect.DeepEqual(old.Progression, next.Progression) || !reflect.DeepEqual(old.Experiment, next.Experiment) {
			rulesChanged = true
		}
	}
	var fields []string
	for _, comparison := range []struct {
		field   string
		changed bool
	}{
		{"type", flagType(before) != flagType(after)},
		{"enabled", before.Enabled != after.Enabled},
		{"killed", before.Killed != after.Killed},
		{"default", !reflect.DeepEqual(before.Default, after.Default)},
		{"rollout", len(rollouts) != 0},
		{"targeting", targetingChanged},
		{"rules", rulesChanged},
		{"variants", !slices.Equal(before.Variants, after.Variants)},
		{"edge", !reflect.DeepEqual(before.Edge, after.Edge)},
		{"allocation", before.Seed != after.Seed},
	} {
		if comparison.changed {
			fields = append(fields, comparison.field)
		}
	}
	return fields, rollouts
}

func sameReleaseFlagGroup(before, after []string) bool {
	if slices.Equal(before, after) {
		return true
	}
	if len(before) != len(after) {
		return false
	}
	members := make(map[string]bool, len(before))
	for _, customer := range before {
		members[customer] = true
	}
	for _, customer := range after {
		if !members[customer] {
			return false
		}
		delete(members, customer)
	}
	return len(members) == 0
}

func flagRolloutBasisPoints(rule Rule) int {
	if rule.Rollout == nil {
		return 10000
	}
	return *rule.Rollout
}

func reflectEqual[T any](a, b T) bool {
	return reflect.DeepEqual(a, b)
}
