package savedinsightnotify

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

const retentionRegressionMetric = "retention_rate_drop"

func (r *Runner) evaluateRetentionRegression(ctx context.Context, si state.SavedInsight, now time.Time) (*insights.RetentionAlertEvaluation, error) {
	saved := insights.SavedRequest(si)
	if saved.Retention == nil {
		return nil, fmt.Errorf("retention drop alert requires a saved retention report")
	}
	ctx, cancel := context.WithTimeout(ctx, api.AnalyticsQueryTimeout)
	defer cancel()
	snapshot, err := insights.CompareRetentionAlertCohorts(ctx, r.Store, si.EnvironmentID, *saved.Retention, si.AlertSegmentProperty, si.AlertMinEntrants,
		api.Plan(si.Plan).AnalyticsRetentionDays(), now)
	if err != nil || snapshot == nil {
		return nil, err
	}
	snapshot.ReportName, snapshot.Alert = si.Name, *saved.Alert
	snapshot.ReturnStep = &saved.Retention.Return
	snapshot.Drop = rateDrop(snapshot.Current.Returned, snapshot.Current.Eligible, snapshot.Previous.Returned, snapshot.Previous.Eligible)
	return snapshot, nil
}

func describeRetentionRegression(msg *alertchannels.Message, snapshot *api.RetentionAlertSnapshot) {
	const date = "2006-01-02"
	units := "accounts"
	if snapshot.Unit == state.AnalyticsUnitSubject {
		units = "users"
	}
	current, previous := snapshot.Current, snapshot.Previous
	msg.Metric = retentionRegressionMetric
	msg.Comparison = "gte"
	msg.Window = fmt.Sprintf("%s %d", snapshot.Period, snapshot.Checkpoint)
	msg.Summary = fmt.Sprintf("Retention at %s %d dropped %.2f percentage points, from %s (%d eligible %s, %s to %s UTC) to %s (%d eligible %s, %s to %s UTC). The alert threshold is %.2f percentage points.",
		snapshot.Period, snapshot.Checkpoint, snapshot.Drop*100,
		formatPercent(previous.Rate), previous.Eligible, units, previous.From.Format(date), previous.Until.Format(date),
		formatPercent(current.Rate), current.Eligible, units, current.From.Format(date), current.Until.Format(date), msg.Threshold*100)
}
