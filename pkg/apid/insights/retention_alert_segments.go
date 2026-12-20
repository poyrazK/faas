package insights

import (
	"cmp"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func retentionEntrySegment(entry state.AnalyticsEntry, property string) string {
	if value, ok := entry.Properties[property]; ok {
		return encodeSegmentValue(value)
	}
	return ""
}

// Use one mapping across both cohorts so each displayed row represents the
// same values. Missing properties stay separate from the pooled tail.
func groupRetentionAlertSegments(property string, current, previous *retentionRun) {
	runs := []*retentionRun{current, previous}
	weights := make(map[string]int64)
	for _, run := range runs {
		for _, entry := range run.units {
			if entry.Breakdown != "" {
				weights[entry.Breakdown]++
			}
		}
	}
	groups := topValues(weights)
	for _, run := range runs {
		run.report.By = "property:" + property
		for i := range run.units {
			entry := &run.units[i]
			entry.Breakdown = groups[entry.Breakdown]
		}
	}
}

func retentionAlertSegments(property string, current, previous retentionAlertWindow) *api.RetentionAlertSegments {
	byGroup := make(map[string]*api.RetentionAlertSegment)
	for key, counts := range current.groups {
		byGroup[key] = &api.RetentionAlertSegment{Current: counts}
	}
	for key, counts := range previous.groups {
		if byGroup[key] == nil {
			byGroup[key] = &api.RetentionAlertSegment{}
		}
		byGroup[key].Previous = counts
	}
	result := &api.RetentionAlertSegments{Property: property, Rows: make([]api.RetentionAlertSegment, 0, len(byGroup))}
	for group, row := range byGroup {
		switch group {
		case "":
			row.Kind = segmentMissingKind
		case api.InsightsOther:
			row.Kind = segmentOtherKind
		default:
			value := group[1:]
			row.Kind, row.Value = segmentValueKind, &value
		}
		// A positive contribution represents a drop, so measure latest to prior.
		drop := weightedRateChange(
			rateSegment{row.Previous.Eligible, row.Previous.Returned, previous.cohort.Eligible},
			rateSegment{row.Current.Eligible, row.Current.Returned, current.cohort.Eligible},
		)
		row.Contribution, row.WithinSegment, row.CohortMix = drop.contribution, drop.withinSegment, drop.mix
		result.Rows = append(result.Rows, *row)
	}
	slices.SortFunc(result.Rows, func(a, b api.RetentionAlertSegment) int {
		if order := cmp.Compare(b.Contribution, a.Contribution); order != 0 {
			return order
		}
		if order := cmp.Compare(b.Current.Eligible+b.Previous.Eligible, a.Current.Eligible+a.Previous.Eligible); order != 0 {
			return order
		}
		if a.Value != nil && b.Value != nil {
			return cmp.Compare(*a.Value, *b.Value)
		}
		return cmp.Compare(a.Kind, b.Kind)
	})
	for _, row := range result.Rows {
		result.WithinSegment += row.WithinSegment
		result.CohortMix += row.CohortMix
	}
	return result
}

func retentionAlertSegmentKey(row api.RetentionAlertSegment) string {
	if row.Value != nil {
		return encodeSegmentValue(*row.Value)
	}
	if row.Kind == segmentOtherKind {
		return api.InsightsOther
	}
	return ""
}

func retentionSegmentCounts(row api.InsightRetentionRow, index int) api.RetentionAlertSegmentCounts {
	if index >= len(row.Eligible) {
		return api.RetentionAlertSegmentCounts{}
	}
	rate := row.Rates[index]
	return api.RetentionAlertSegmentCounts{Eligible: row.Eligible[index], Returned: row.Returned[index], Rate: &rate}
}
