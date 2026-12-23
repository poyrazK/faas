package savedinsightnotify

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	funnelRegressionMetric = "funnel_conversion_drop"
	// Give named contributions in notifications only with observations on both sides.
	funnelSegmentNotifyMinEntrants = 10
)

type funnelRegression struct {
	funnel  api.InsightFunnelRequest
	alert   api.SavedInsightAlert
	periods api.InsightFunnelPeriodComparison
	drop    float64
}

func (r *Runner) evaluateFunnelRegression(ctx context.Context, si state.SavedInsight, now time.Time) (*funnelRegression, error) {
	saved := insights.SavedRequest(si)
	saved.Funnel.By = ""
	ctx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	periods, err := insights.CompareFunnelPeriods(ctx, r.Store, si.EnvironmentID, api.InsightFunnelPeriodRequest{
		Funnel: *saved.Funnel, RangeDays: si.RangeDays, SegmentProperty: saved.Alert.SegmentProperty,
	}, api.Plan(si.Plan).AnalyticsRetentionDays(), now)
	if err != nil {
		return nil, err
	}
	if periods.RangeDays != periods.RequestedRangeDays || !eligibleFunnelPeriod(periods.Current, si.AlertMinEntrants) ||
		!eligibleFunnelPeriod(periods.Previous, si.AlertMinEntrants) {
		return nil, nil
	}
	current, previous := periods.Current.Steps, periods.Previous.Steps
	drop := conversionDrop(current[len(current)-1], current[0], previous[len(previous)-1], previous[0])
	return &funnelRegression{funnel: *saved.Funnel, alert: *saved.Alert, periods: periods, drop: drop}, nil
}

func eligibleFunnelPeriod(funnel api.InsightFunnel, minimum int) bool {
	return !funnel.Truncated && (funnel.Cohort == nil || !funnel.Cohort.Truncated) &&
		len(funnel.Steps) > 0 && funnel.Steps[0].Units >= int64(max(1, minimum))
}

func conversionDrop(current, currentBase, previous, previousBase api.InsightFunnelStep) float64 {
	return rateDrop(current.Units, currentBase.Units, previous.Units, previousBase.Units)
}

func rateDrop(current, currentBase, previous, previousBase int64) float64 {
	// Cross-multiply counts before dividing so a drop exactly at the threshold
	// does not round below it when two already-rounded percentages are subtracted.
	numerator := previous*currentBase - current*previousBase
	return float64(numerator) / float64(currentBase*previousBase)
}

func (r *funnelRegression) describe(msg *alertchannels.Message) {
	current, previous := r.periods.Current.Steps, r.periods.Previous.Steps
	msg.Metric = funnelRegressionMetric
	msg.Comparison = "gte"
	msg.Summary = fmt.Sprintf("Current conversion %s (%d entrants). Previous conversion %s (%d entrants). Change %+.2f percentage points over %d-day entry periods. Alert threshold is a drop of %.2f percentage points.",
		formatPercent(current[len(current)-1].ConversionFromFirst), current[0].Units,
		formatPercent(previous[len(previous)-1].ConversionFromFirst), previous[0].Units,
		-r.drop*100, r.periods.RangeDays, msg.Threshold*100)

	var largest float64
	var step int
	for i := 1; i < len(current); i++ {
		if current[i-1].Units > 0 && previous[i-1].Units > 0 {
			if drop := conversionDrop(current[i], current[i-1], previous[i], previous[i-1]); drop > largest {
				largest, step = drop, i
			}
		}
	}
	if step > 0 {
		msg.Summary += fmt.Sprintf(" Largest step drop was %s → %s, from %s to %s (%.2f percentage points).",
			current[step-1].Event, current[step].Event, formatPercent(previous[step].ConversionFromPrev),
			formatPercent(current[step].ConversionFromPrev), largest*100)
	}
	if segment := r.leadingSegment(); segment != nil {
		msg.Summary += fmt.Sprintf(" Segment %s=%s contributed %+.2f percentage points to the overall change.",
			segment.Filter.Property, strconv.QuoteToGraphic(*segment.Filter.Value), segment.Impact.Contribution*100)
	}
}

func (r *funnelRegression) leadingSegment() *api.InsightFunnelPeriodSegment {
	segments := r.periods.Segments
	if segments == nil || segments.Impact == nil || r.drop == 0 {
		return nil
	}
	// A positive drop means an overall decline. Rank contributions in the
	// same direction as the observed change.
	direction := math.Copysign(1, -r.drop)
	var leading *api.InsightFunnelPeriodSegment
	var strongest float64
	for i := range segments.Rows {
		row := &segments.Rows[i]
		if row.Filter.Kind != "value" || row.Filter.Value == nil || row.Impact == nil ||
			row.Current.Entrants < funnelSegmentNotifyMinEntrants || row.Previous.Entrants < funnelSegmentNotifyMinEntrants {
			continue
		}
		if contribution := direction * row.Impact.Contribution; contribution > strongest {
			strongest, leading = contribution, row
		}
	}
	if math.Round(strongest*10_000) == 0 {
		return nil
	}
	return leading
}
