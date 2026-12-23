package insights

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type RetentionAlertEvaluation struct {
	api.RetentionAlertSnapshot
	MissedAccounts []state.SavedRetentionMissedAccount
}

type retentionAlertWindow struct {
	cohort api.RetentionAlertCohort
	groups map[string]api.RetentionAlertSegmentCounts
}

func retentionAlertCheckpoint(req api.InsightRetentionRequest) (period string, checkpoint int, days int) {
	period, days = "day", 1
	if req.Period == "week" {
		period, days = "week", 7
	}
	checkpoint = req.Periods
	if checkpoint == 0 {
		checkpoint = DefaultRetentionPeriods
	}
	return period, checkpoint, days
}

// CompareRetentionAlertCohorts measures the same checkpoint on the two most
// recent UTC cohorts whose return windows are complete. Querying entry cohorts
// separately lets a returning account contribute once to each actual cohort.
func CompareRetentionAlertCohorts(ctx context.Context, store Store, environmentID string, req api.InsightRetentionRequest, segmentProperty string, minimum, retentionDays int, now time.Time) (*RetentionAlertEvaluation, error) {
	period, checkpoint, days := retentionAlertCheckpoint(req)
	span := time.Duration(days) * 24 * time.Hour
	until := periodStart(now, period == "week").Add(-time.Duration(checkpoint) * span)
	middle, start := until.Add(-span), until.Add(-2*span)
	if (checkpoint+2)*days > min(retentionDays, api.AnalyticsHotDays) {
		return nil, invalid("retained history must cover both completed retention cohorts")
	}
	oldest := periodStart(now, false).AddDate(0, 0, -retentionDays)
	if start.Before(oldest) || start.Before(api.AnalyticsHotStart(now)) {
		// A weekly cohort can age out before the next week completes.
		return nil, nil
	}
	req.By = ""
	query := RetentionQuery{EnvironmentID: environmentID, Request: req, Range: Range{From: middle, Until: until}, Now: now, segmentProperty: segmentProperty}
	latest, err := prepareRetention(ctx, store, query)
	if err != nil {
		return nil, err
	}
	if !retentionAlertPopulation(latest, minimum) {
		return nil, nil
	}
	if latest.report.Cohort != nil {
		query.cohortRefreshedAt = &latest.report.Cohort.RefreshedAt
	}
	query.Range = Range{From: start, Until: middle}
	prior, err := prepareRetention(ctx, store, query)
	if err != nil {
		return nil, err
	}
	if !retentionAlertPopulation(prior, minimum) {
		return nil, nil
	}
	if segmentProperty != "" {
		groupRetentionAlertSegments(segmentProperty, &latest, &prior)
	}
	capture := segmentProperty != "" && latest.report.Unit == state.AnalyticsUnitCustomer
	var current *retentionAlertWindow
	var missed map[string][]string
	if capture {
		current, missed, err = measureRetentionAlertAccounts(ctx, store, latest, checkpoint, now)
	} else {
		current, err = measureRetentionAlertWindow(ctx, store, latest, checkpoint, minimum, now)
	}
	if err != nil || current == nil {
		return nil, err
	}
	previous, err := measureRetentionAlertWindow(ctx, store, prior, checkpoint, minimum, now)
	if err != nil || previous == nil {
		return nil, err
	}
	out := &RetentionAlertEvaluation{RetentionAlertSnapshot: api.RetentionAlertSnapshot{
		Unit: latest.report.Unit, Period: period, Checkpoint: checkpoint, Current: current.cohort, Previous: previous.cohort,
		MissedAccountsCaptured: capture,
	}}
	if segmentProperty != "" {
		out.Segments = retentionAlertSegments(segmentProperty, *current, *previous)
		for i, row := range out.Segments.Rows {
			for _, id := range missed[retentionAlertSegmentKey(row)] {
				out.MissedAccounts = append(out.MissedAccounts, state.SavedRetentionMissedAccount{Segment: i, CustomerID: id})
			}
		}
	}
	return out, nil
}

func retentionAlertPopulation(run retentionRun, minimum int) bool {
	return !run.report.Truncated && (run.report.Cohort == nil || !run.report.Cohort.Truncated) && len(run.units) >= max(minimum, 1)
}

func measureRetentionAlertWindow(ctx context.Context, store Store, run retentionRun, checkpoint, minimum int, now time.Time) (*retentionAlertWindow, error) {
	result, err := run.measure(ctx, store, now)
	if err != nil {
		return nil, err
	}
	row := result.Overall
	if len(row.Eligible) < checkpoint {
		return nil, nil
	}
	index := checkpoint - 1
	if row.Eligible[index] < int64(max(minimum, 1)) || row.Eligible[index] != row.Units {
		return nil, nil
	}
	out := &retentionAlertWindow{
		cohort: api.RetentionAlertCohort{From: result.From, Until: result.Until, Eligible: row.Eligible[index], Returned: row.Returned[index], Rate: row.Rates[index]},
		groups: make(map[string]api.RetentionAlertSegmentCounts, len(result.Breakdowns)),
	}
	for _, group := range result.Breakdowns {
		out.groups[group.Value] = retentionSegmentCounts(group, index)
	}
	return out, nil
}

// Derive both the latest cohort's counts and its missed membership from one
// return read so an event arriving during the check cannot split the evidence.
func measureRetentionAlertAccounts(ctx context.Context, store Store, run retentionRun, checkpoint int, now time.Time) (*retentionAlertWindow, map[string][]string, error) {
	if !run.periodEnded(run.report.From, checkpoint, now) {
		return nil, nil, nil
	}
	steps := make([]state.AnalyticsStep, 0, len(run.units))
	for _, unit := range run.units {
		steps = append(steps, run.returnStep(unit, checkpoint))
	}
	returned, err := store.AnalyticsNextSteps(ctx, run.returnMatch, run.report.Unit, steps)
	if err != nil {
		return nil, nil, err
	}
	if err := run.checkCohorts(ctx, store); err != nil {
		return nil, nil, err
	}
	out := &retentionAlertWindow{
		cohort: api.RetentionAlertCohort{From: run.report.From, Until: run.report.Until, Eligible: int64(len(run.units)), Returned: int64(len(returned)), Rate: float64(len(returned)) / float64(len(run.units))},
		groups: map[string]api.RetentionAlertSegmentCounts{},
	}
	missed := map[string][]string{}
	for _, unit := range run.units {
		group := out.groups[unit.Breakdown]
		group.Eligible++
		if _, ok := returned[unit.Unit.Key()]; ok {
			group.Returned++
		} else {
			missed[unit.Breakdown] = append(missed[unit.Breakdown], unit.Unit.CustomerID)
		}
		out.groups[unit.Breakdown] = group
	}
	for key, group := range out.groups {
		rate := float64(group.Returned) / float64(group.Eligible)
		group.Rate = &rate
		out.groups[key] = group
	}
	return out, missed, nil
}
