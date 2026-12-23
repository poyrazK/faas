package savedinsightnotify

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestLeadingFunnelAlertSegment(t *testing.T) {
	row := func(value string, entrants int64, impact float64) api.InsightFunnelPeriodSegment {
		return api.InsightFunnelPeriodSegment{
			Filter:   api.InsightFunnelSegmentFilter{Kind: "value", Value: &value},
			Current:  api.InsightFunnelPeriodSegmentCounts{Entrants: entrants},
			Previous: api.InsightFunnelPeriodSegmentCounts{Entrants: 20},
			Impact:   &api.InsightFunnelSegmentImpact{Contribution: impact},
		}
	}
	segments := &api.InsightFunnelPeriodSegments{
		Impact: &api.InsightFunnelSegmentImpact{},
		Rows: []api.InsightFunnelPeriodSegment{
			row("small", 9, -0.05),
			row("mobile", 10, -0.04),
			row("desktop", 30, 0.03),
			{Filter: api.InsightFunnelSegmentFilter{Kind: "missing"}, Impact: &api.InsightFunnelSegmentImpact{Contribution: -0.06}},
		},
	}
	regression := funnelRegression{
		periods: api.InsightFunnelPeriodComparison{Segments: segments},
		drop:    0.04,
	}
	if leading := regression.leadingSegment(); leading == nil || *leading.Filter.Value != "mobile" {
		t.Fatalf("leading contribution to a decline = %+v", leading)
	}
	regression.drop = -0.03
	if leading := regression.leadingSegment(); leading == nil || *leading.Filter.Value != "desktop" {
		t.Fatalf("leading contribution to an improvement = %+v", leading)
	}
	regression.drop, segments.Rows[1].Previous.Entrants = 0.04, 9
	if leading := regression.leadingSegment(); leading != nil {
		t.Fatalf("highlights a segment with too few entrants in the previous period: %+v", leading)
	}
}
