package insights

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	segmentValueKind   = "value"
	segmentMissingKind = "missing"
	segmentOtherKind   = "other"
)

// Prefix property values so missing properties and the pooled bucket remain
// distinct from literal event values, including the empty string.
func encodeSegmentValue(value string) string { return "=" + value }

func funnelPeriodSegments(property string, periods api.InsightFunnelPeriodComparison, current, previous []map[string]int64) *api.InsightFunnelPeriodSegments {
	entryWeights := make(map[string]int64, len(current[0])+len(previous[0]))
	for _, side := range [][]map[string]int64{current, previous} {
		for value, count := range side[0] {
			if value != "" {
				entryWeights[value] += count
			}
		}
	}
	grouper := topValues(entryWeights)
	retained := retainedFunnelSegmentValues(grouper)

	byGroup := func(side []map[string]int64) map[string]api.InsightFunnelPeriodSegmentCounts {
		result := make(map[string]api.InsightFunnelPeriodSegmentCounts, len(retained)+2)
		for value, count := range side[0] {
			group := grouper[value]
			entry := result[group]
			entry.Entrants += count
			entry.Converted += side[len(side)-1][value]
			result[group] = entry
		}
		return result
	}
	currentGroups, previousGroups := byGroup(current), byGroup(previous)
	for value := range previousGroups {
		if _, exists := currentGroups[value]; !exists {
			currentGroups[value] = api.InsightFunnelPeriodSegmentCounts{}
		}
	}

	result := &api.InsightFunnelPeriodSegments{Property: property, Rows: make([]api.InsightFunnelPeriodSegment, 0, len(currentGroups))}
	currentTotal, previousTotal := periods.Current.Steps[0].Units, periods.Previous.Steps[0].Units
	if currentTotal > 0 && previousTotal > 0 && completeFunnelPeriod(periods.Current) && completeFunnelPeriod(periods.Previous) {
		result.Impact = &api.InsightFunnelSegmentImpact{}
	}
	for group, counts := range currentGroups {
		row := api.InsightFunnelPeriodSegment{
			Filter: funnelSegmentFilter(property, group, retained), Current: counts, Previous: previousGroups[group],
		}
		if result.Impact != nil {
			impact := segmentImpact(row.Current, row.Previous, currentTotal, previousTotal)
			row.Impact = &impact
			result.Impact.Contribution += impact.Contribution
			result.Impact.ConversionRate += impact.ConversionRate
			result.Impact.EntrantMix += impact.EntrantMix
		}
		result.Rows = append(result.Rows, row)
	}
	if result.Impact != nil {
		last := len(periods.Current.Steps) - 1
		// Using the overall rates avoids sorting by the sign of accumulated rounding error.
		result.Impact.Contribution = periods.Current.Steps[last].ConversionFromFirst - periods.Previous.Steps[last].ConversionFromFirst
	}
	sortFunnelPeriodSegments(result)
	return result
}

func retainedFunnelSegmentValues(groups map[string]string) []string {
	retained := make([]string, 0, api.AnalyticsMaxBreakdownValues)
	for key, group := range groups {
		if group != api.InsightsOther {
			retained = append(retained, key[1:])
		}
	}
	slices.Sort(retained)
	return retained
}

func funnelSegmentFilter(property, group string, retained []string) api.InsightFunnelSegmentFilter {
	filter := api.InsightFunnelSegmentFilter{Property: property}
	switch group {
	case "":
		filter.Kind = segmentMissingKind
	case api.InsightsOther:
		filter.Kind, filter.ExcludeValues = segmentOtherKind, retained
	default:
		value := group[1:]
		filter.Kind, filter.Value = segmentValueKind, &value
	}
	return filter
}

func completeFunnelPeriod(period api.InsightFunnel) bool {
	return !period.Truncated && (period.Cohort == nil || !period.Cohort.Truncated)
}

func segmentImpact(current, previous api.InsightFunnelPeriodSegmentCounts, currentTotal, previousTotal int64) api.InsightFunnelSegmentImpact {
	change := weightedRateChange(rateSegment{current.Entrants, current.Converted, currentTotal},
		rateSegment{previous.Entrants, previous.Converted, previousTotal})
	return api.InsightFunnelSegmentImpact{
		Contribution: change.contribution, ConversionRate: change.withinSegment, EntrantMix: change.mix,
	}
}

func sortFunnelPeriodSegments(result *api.InsightFunnelPeriodSegments) {
	slices.SortFunc(result.Rows, func(a, b api.InsightFunnelPeriodSegment) int {
		if result.Impact != nil {
			var order int
			switch {
			case result.Impact.Contribution < 0:
				order = cmp.Compare(a.Impact.Contribution, b.Impact.Contribution)
			case result.Impact.Contribution > 0:
				order = cmp.Compare(b.Impact.Contribution, a.Impact.Contribution)
			default:
				order = cmp.Compare(math.Abs(b.Impact.Contribution), math.Abs(a.Impact.Contribution))
			}
			if order != 0 {
				return order
			}
		}
		if order := cmp.Compare(b.Current.Entrants+b.Previous.Entrants, a.Current.Entrants+a.Previous.Entrants); order != 0 {
			return order
		}
		if a.Filter.Value != nil && b.Filter.Value != nil {
			return strings.Compare(*a.Filter.Value, *b.Filter.Value)
		}
		return strings.Compare(a.Filter.Kind, b.Filter.Kind)
	})
}

func funnelSegmentMatcher(filter api.InsightFunnelSegmentFilter) (func(string) bool, error) {
	if !ValidPropertyKey(filter.Property) {
		return nil, invalid("segment property must be a valid event property key")
	}
	validValue := func(value string) bool {
		return len(value) <= api.AnalyticsPropertyValueMaxBytes && !strings.ContainsRune(value, 0)
	}
	switch filter.Kind {
	case segmentValueKind:
		if filter.Value != nil && len(filter.ExcludeValues) == 0 && validValue(*filter.Value) {
			key := encodeSegmentValue(*filter.Value)
			return func(value string) bool { return value == key }, nil
		}
	case segmentMissingKind:
		if filter.Value == nil && len(filter.ExcludeValues) == 0 {
			return func(value string) bool { return value == "" }, nil
		}
	case segmentOtherKind:
		if filter.Value == nil && len(filter.ExcludeValues) <= api.AnalyticsMaxBreakdownValues {
			excluded := map[string]bool{}
			for _, value := range filter.ExcludeValues {
				if !validValue(value) {
					return nil, invalid("segment exclusions must be valid event property values")
				}
				excluded[encodeSegmentValue(value)] = true
			}
			return func(value string) bool { return value != "" && !excluded[value] }, nil
		}
	}
	return nil, invalid("segment must select a value, a missing property, or other property values")
}
