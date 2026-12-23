package insights

import (
	"cmp"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

type ReleaseRecoveryValidationSegments struct {
	Property string                             `json:"property"`
	Rows     []ReleaseRecoveryValidationSegment `json:"rows"`
}

type ReleaseRecoveryValidationSegment struct {
	Filter          api.InsightFunnelSegmentFilter         `json:"filter"`
	Before          ReleaseRecoveryValidationSegmentCounts `json:"before"`
	After           ReleaseRecoveryValidationSegmentCounts `json:"after"`
	DropOffChangePP *float64                               `json:"drop_off_change_pp,omitempty"`
}

type ReleaseRecoveryValidationSegmentCounts struct {
	ReachedStep int `json:"reached_step"`
	HitPath     int `json:"hit_path"`
}

// Both periods use the same value buckets. The empty key is reserved for a
// missing property, distinct from an explicitly empty property value.
func recoveryValidationGroups(before, after funnelDropOffSample) map[string]string {
	weights := make(map[string]int64)
	for _, sample := range []funnelDropOffSample{before, after} {
		for _, entrant := range sample.run.traced {
			if value := entrant.breakdown; value != "" {
				weights[value]++
			}
		}
	}
	return topValues(weights)
}

func recoveryValidationSegments(property string, groups map[string]string, before, after map[string]ReleaseRecoveryValidationSegmentCounts) *ReleaseRecoveryValidationSegments {
	if len(before)+len(after) == 0 {
		return nil
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			before[key] = ReleaseRecoveryValidationSegmentCounts{}
		}
	}
	retained := retainedFunnelSegmentValues(groups)
	result := &ReleaseRecoveryValidationSegments{Property: property, Rows: make([]ReleaseRecoveryValidationSegment, 0, len(before))}
	for group, beforeCounts := range before {
		row := ReleaseRecoveryValidationSegment{
			Filter: funnelSegmentFilter(property, group, retained), Before: beforeCounts, After: after[group],
		}
		change, total := recoveryDropOffChange(row.Before.HitPath, row.Before.ReachedStep, row.After.HitPath, row.After.ReachedStep)
		if total > 0 {
			points := 100 * float64(change) / float64(total)
			row.DropOffChangePP = &points
		}
		result.Rows = append(result.Rows, row)
	}
	slices.SortFunc(result.Rows, compareRecoveryValidationSegments)
	return result
}

func compareRecoveryValidationSegments(a, b ReleaseRecoveryValidationSegment) int {
	if a.DropOffChangePP != nil && b.DropOffChangePP != nil {
		if order := cmp.Compare(*b.DropOffChangePP, *a.DropOffChangePP); order != 0 {
			return order
		}
	} else if a.DropOffChangePP != nil {
		return -1
	} else if b.DropOffChangePP != nil {
		return 1
	}
	if order := cmp.Compare(a.Filter.Kind, b.Filter.Kind); order != 0 {
		return order
	}
	if a.Filter.Value != nil && b.Filter.Value != nil {
		return cmp.Compare(*a.Filter.Value, *b.Filter.Value)
	}
	return 0
}
