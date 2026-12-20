package insights

import (
	"fmt"
	"math"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestRetentionAlertSegmentsGroupBothCohortsAndKeepMissingDistinct(t *testing.T) {
	current, previous := retentionRun{}, retentionRun{}
	add := func(run *retentionRun, value string, count int) {
		for range count {
			run.units = append(run.units, state.AnalyticsCohortUnit{Breakdown: value})
		}
	}
	add(&current, "", 1)
	add(&current, encodeSegmentValue(""), 2)
	add(&previous, encodeSegmentValue(api.InsightsOther), 2)
	for i := range api.AnalyticsMaxBreakdownValues {
		value := encodeSegmentValue(fmt.Sprintf("value%02d", i))
		add(&current, value, 1)
		add(&previous, value, 1)
	}
	add(&previous, encodeSegmentValue("z-tail"), 1)
	groupRetentionAlertSegments("device", &current, &previous)
	if current.units[0].Breakdown != "" || current.units[1].Breakdown != encodeSegmentValue("") ||
		previous.units[0].Breakdown != encodeSegmentValue(api.InsightsOther) {
		t.Fatalf("missing, empty and literal Other must stay distinct: %+v, %+v", current.units[:3], previous.units[:2])
	}
	for i := range api.AnalyticsMaxBreakdownValues {
		if current.units[3+i].Breakdown != previous.units[2+i].Breakdown {
			t.Fatalf("segment %d grouped differently between cohorts", i)
		}
	}
	if previous.units[len(previous.units)-1].Breakdown != api.InsightsOther {
		t.Fatal("the pooled tail lost a value unique to the previous cohort")
	}
}

func TestRetentionAlertSegmentsAssignOneSidedChangesToMix(t *testing.T) {
	counts := func(eligible, returned int64) api.RetentionAlertSegmentCounts {
		rate := float64(returned) / float64(eligible)
		return api.RetentionAlertSegmentCounts{Eligible: eligible, Returned: returned, Rate: &rate}
	}
	current := retentionAlertWindow{cohort: api.RetentionAlertCohort{Eligible: 10, Returned: 7},
		groups: map[string]api.RetentionAlertSegmentCounts{"": counts(6, 3), encodeSegmentValue("mobile"): counts(4, 4)}}
	previous := retentionAlertWindow{cohort: api.RetentionAlertCohort{Eligible: 10, Returned: 8},
		groups: map[string]api.RetentionAlertSegmentCounts{"": counts(4, 2), encodeSegmentValue("mobile"): counts(4, 4), encodeSegmentValue(""): counts(2, 2)}}
	segments := retentionAlertSegments("device", current, previous)
	first := segments.Rows[0]
	if first.Kind != segmentValueKind || first.Value == nil || *first.Value != "" ||
		first.Current.Rate != nil || first.Previous.Rate == nil || *first.Previous.Rate != 1 ||
		first.CohortMix != 0.2 || first.WithinSegment != 0 || segments.WithinSegment != 0 ||
		math.Abs(segments.CohortMix-0.1) > 1e-12 {
		t.Fatalf("one-sided rate and mix: %+v", segments)
	}
}
