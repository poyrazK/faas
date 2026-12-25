package insights

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

type FunnelReleaseHistory interface {
	ListProjectReleaseActivationEvents(ctx context.Context, accountID, projectID, environment string, before cursor.Key, limit int) ([]api.ProjectReleaseActivation, error)
}

func OverlappingFunnelRelease(ctx context.Context, history FunnelReleaseHistory, accountID, projectID, environment string, comparison api.InsightFunnelReleaseComparison) (*api.ProjectReleaseActivation, error) {
	return releaseWithin(ctx, history, accountID, projectID, environment, comparison.Activation.ID,
		Range{From: comparison.Comparison.Previous.From, Until: comparison.ObservationUntil})
}

// releaseWithin returns the latest release other than exclude in the range.
func releaseWithin(ctx context.Context, history FunnelReleaseHistory, accountID, projectID, environment, exclude string, r Range) (*api.ProjectReleaseActivation, error) {
	// The selected activation can occupy at most one row in this descending list.
	end := cursor.Key{CreatedAt: r.Until, ID: uuid.Nil.String()}
	releases, err := history.ListProjectReleaseActivationEvents(ctx, accountID, projectID, environment, end, 2)
	if err != nil {
		return nil, err
	}
	for _, release := range releases {
		if release.ID != exclude && !release.RecordedAt.Before(r.From) {
			return &release, nil
		}
	}
	return nil, nil
}

type FunnelReleaseNotReady struct {
	ReadyAt time.Time
}

func (e *FunnelReleaseNotReady) Error() string {
	return fmt.Sprintf("%s: the first full entry day after this release finishes its conversion window at %s",
		ErrInvalid, e.ReadyAt.Format(time.RFC3339Nano))
}

func (e *FunnelReleaseNotReady) Unwrap() error { return ErrInvalid }

// ValidateFunnelReleaseMonitorWindow checks that both one-day entry periods,
// including their full conversion windows, can fit in retained raw events.
func ValidateFunnelReleaseMonitorWindow(funnel api.InsightFunnelRequest, retentionDays int) error {
	const day = 24 * time.Hour
	window, err := funnelWindow(funnel.Window)
	if err != nil {
		return err
	}
	if time.Duration(min(retentionDays, api.AnalyticsHotDays))*day < 2*(day+window) {
		return invalid("this funnel’s conversion window is too long for a one-day release comparison within the retained event history")
	}
	return nil
}

// CompareFunnelRelease anchors each entry period to a captured release. The
// earlier entrants have their full conversion window before the switch.
func CompareFunnelRelease(ctx context.Context, store Store, environmentID string, activation api.ProjectReleaseActivation, alert api.FunnelAlertSnapshot, retentionDays int, now time.Time) (api.InsightFunnelReleaseComparison, error) {
	req := api.InsightFunnelPeriodRequest{
		Funnel: alert.Funnel, RangeDays: alert.Comparison.RequestedRangeDays, SegmentProperty: alert.Alert.SegmentProperty,
	}
	if alert.Comparison.Current.Window != "" {
		req.Funnel.Window = alert.Comparison.Current.Window
	}
	var cohortRefreshedAt *time.Time
	if cohort := alert.Comparison.Current.Cohort; cohort != nil {
		cohortRefreshedAt = &cohort.RefreshedAt
	}
	return compareFunnelRelease(ctx, store, environmentID, activation, req, cohortRefreshedAt, retentionDays, now)
}

// CompareSavedFunnelRelease uses the saved definition and current cohort membership.
func CompareSavedFunnelRelease(ctx context.Context, store Store, environmentID string, activation api.ProjectReleaseActivation, req api.InsightFunnelPeriodRequest, retentionDays int, now time.Time) (api.InsightFunnelReleaseComparison, error) {
	return compareFunnelRelease(ctx, store, environmentID, activation, req, nil, retentionDays, now)
}

func compareFunnelRelease(ctx context.Context, store Store, environmentID string, activation api.ProjectReleaseActivation, req api.InsightFunnelPeriodRequest, cohortRefreshedAt *time.Time, retentionDays int, now time.Time) (api.InsightFunnelReleaseComparison, error) {
	comparison, until, err := compareFunnelAround(ctx, store, environmentID, activation.RecordedAt, activation.RecordedAt, req, cohortRefreshedAt, retentionDays, now)
	if err != nil {
		return api.InsightFunnelReleaseComparison{}, err
	}
	return api.InsightFunnelReleaseComparison{Activation: activation, Comparison: comparison, ObservationUntil: until}, nil
}

// compareFunnelAround compares entrants who had finished converting by leave
// with entrants from enter on. It also returns the end of the last conversion
// window.
func compareFunnelAround(ctx context.Context, store Store, environmentID string, leave, enter time.Time, req api.InsightFunnelPeriodRequest, cohortRefreshedAt *time.Time, retentionDays int, now time.Time) (api.InsightFunnelPeriodComparison, time.Time, error) {
	var out api.InsightFunnelPeriodComparison
	window, err := funnelWindow(req.Funnel.Window)
	if err != nil {
		return out, time.Time{}, err
	}
	before, after, days, err := funnelReleaseEntryRanges(leave, enter, window, req.RangeDays, retentionDays, now)
	if err != nil {
		return out, time.Time{}, err
	}
	query := FunnelQuery{
		EnvironmentID: environmentID, Request: req.Funnel, Range: after,
		fullConversionWindow: true, entryProperty: req.SegmentProperty, cohortRefreshedAt: cohortRefreshedAt,
	}
	out, err = compareFunnelEntryWindows(ctx, store, query, before, days, req.RangeDays)
	return out, after.Until.Add(window), err
}

func funnelReleaseEntryRanges(leave, at time.Time, window time.Duration, requestedDays, retentionDays int, now time.Time) (Range, Range, int, error) {
	const day = 24 * time.Hour
	leave, at = leave.UTC(), at.UTC()
	if at.IsZero() || leave.IsZero() || leave.After(at) {
		return Range{}, Range{}, 0, invalid("the release has no recorded activation time")
	}
	if retentionDays <= 0 {
		return Range{}, Range{}, 0, invalid("the plan keeps no events for this query")
	}
	if requestedDays < 1 || requestedDays > api.AnalyticsQueryMaxDays {
		return Range{}, Range{}, 0, invalid("the saved comparison has no usable entry range")
	}

	beforeUntil := leave.Add(-window)
	now = now.UTC().Truncate(time.Microsecond)
	oldest := now.AddDate(0, 0, -retentionDays)
	if hot := api.AnalyticsHotStart(now); oldest.Before(hot) {
		oldest = hot
	}
	beforeDays := int(beforeUntil.Sub(oldest) / day)
	if beforeDays < 1 {
		return Range{}, Range{}, 0, invalid("retained history does not cover a full entry day and conversion window before this release")
	}
	afterDays := int(now.Sub(at.Add(window)) / day)
	if afterDays < 1 {
		return Range{}, Range{}, 0, &FunnelReleaseNotReady{ReadyAt: at.Add(day + window)}
	}
	days := min(requestedDays, beforeDays, afterDays)
	span := time.Duration(days) * day
	return Range{From: beforeUntil.Add(-span), Until: beforeUntil}, Range{From: at, Until: at.Add(span)}, days, nil
}
