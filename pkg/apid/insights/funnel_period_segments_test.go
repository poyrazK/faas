package insights

import (
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFunnelPeriodSegmentBucketsMatchAcrossPeriods(t *testing.T) {
	current := []map[string]int64{{"": 1}, {"": 1}}
	previous := []map[string]int64{{encodeSegmentValue(""): 1, encodeSegmentValue(api.InsightsOther): 1}, {}}
	for i := 0; i < api.AnalyticsMaxBreakdownValues; i++ {
		key := encodeSegmentValue(fmt.Sprintf("device-%02d", i))
		current[0][key], previous[0][key] = 20, 10
	}
	periods := api.InsightFunnelPeriodComparison{
		Current:  api.InsightFunnel{Steps: []api.InsightFunnelStep{{Units: 401}, {Units: 1}}},
		Previous: api.InsightFunnel{Steps: []api.InsightFunnelStep{{Units: 202}, {}}},
	}
	result := funnelPeriodSegments("device", periods, current, previous)
	if len(result.Rows) != api.AnalyticsMaxBreakdownValues+2 {
		t.Fatalf("expected named, missing, and other rows, got %d", len(result.Rows))
	}
	for _, row := range result.Rows {
		matcher, err := funnelSegmentMatcher(row.Filter)
		if err != nil {
			t.Fatal(err)
		}
		for _, check := range []struct {
			entries map[string]int64
			want    int64
		}{{current[0], row.Current.Entrants}, {previous[0], row.Previous.Entrants}} {
			var matched int64
			for key, entries := range check.entries {
				if matcher(key) {
					matched += entries
				}
			}
			if matched != check.want {
				t.Errorf("filter %+v matched %d entrants, want %d", row.Filter, matched, check.want)
			}
		}
		if row.Filter.Kind == segmentMissingKind && (row.Previous.Entrants != 0 || row.Impact.ConversionRate != 0) {
			t.Errorf("a segment absent from one period should contribute through mix: %+v", row)
		}
	}

	periods.Previous.Truncated = true
	partial := funnelPeriodSegments("device", periods, current, previous)
	if partial.Impact != nil || len(partial.Rows) != len(result.Rows) || partial.Rows[0].Impact != nil {
		t.Fatalf("partial data should retain counts without contributions: %+v", partial)
	}
}
