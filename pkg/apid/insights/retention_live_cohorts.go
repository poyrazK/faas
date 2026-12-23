package insights

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

func validLiveRetentionCohorts(req api.InsightRetentionRequest, unit string) error {
	if req.ComparisonCohort != "" {
		if err := validLiveCohortPair(req.Cohort, req.ComparisonCohort); err != nil {
			return err
		}
	}
	if req.Cohort != "" {
		if !flags.ValidKey(req.Cohort) {
			return invalid("choose a valid cohort key")
		}
		if unit != state.AnalyticsUnitCustomer || req.CohortID != "" || req.By != "" {
			return invalid("live retention cohorts use account units without saved cohorts or a breakdown")
		}
	}
	return nil
}

func prepareLiveRetention(ctx context.Context, store Store, q RetentionQuery, run retentionRun) (retentionRun, error) {
	primary, err := liveAnalyticsCohort(ctx, store, q.EnvironmentID, q.Request.Cohort)
	if err != nil {
		if q.cohortRefreshedAt != nil && errors.Is(err, ErrInvalid) {
			return retentionRun{}, ErrTrendCohortChanged
		}
		return retentionRun{}, err
	}
	if q.cohortRefreshedAt != nil && !primary.RefreshedAt.Equal(*q.cohortRefreshedAt) {
		return retentionRun{}, ErrTrendCohortChanged
	}
	baseline, err := liveAnalyticsCohort(ctx, store, q.EnvironmentID, q.Request.ComparisonCohort)
	if err != nil {
		return retentionRun{}, err
	}
	cohortStore, ok := store.(state.AnalyticsLiveCohortEntryStore)
	if !ok {
		return retentionRun{}, errors.New("analytics cohort entries unavailable")
	}
	run.liveCohorts = []*state.AnalyticsCohort{primary}
	ids := []string{primary.ID}
	if baseline != nil {
		run.liveCohorts = append(run.liveCohorts, baseline)
		ids = append(ids, baseline.ID)
	}
	match := state.AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: q.Request.Start.Event,
		From: q.Range.From, Until: q.Range.Until, Properties: q.Request.Start.Where}
	entries, err := cohortStore.AnalyticsEntriesFromLiveCohorts(ctx, match, ids, api.AnalyticsQueryMaxUnits+1)
	if err != nil {
		return retentionRun{}, err
	}
	asOf := q.Now.UTC()
	run.report.AsOf, run.report.Cohort = &asOf, liveAnalyticsCohortInfo(primary)
	for _, cohort := range run.liveCohorts {
		members := entries[cohort.ID]
		run.report.Truncated = run.report.Truncated || cohort.Truncated || len(members) > api.AnalyticsQueryMaxUnits
		// Group the return query by membership when comparing. An account in both
		// cohorts contributes independently to both rows in the same event read.
		group := ""
		if baseline != nil {
			group = cohort.Key
		}
		for _, entry := range members[:min(len(members), api.AnalyticsQueryMaxUnits)] {
			breakdown := group
			if q.segmentProperty != "" {
				breakdown = retentionEntrySegment(entry, q.segmentProperty)
			}
			run.units = append(run.units, state.AnalyticsCohortUnit{
				Unit: entry.Unit, FirstAt: entry.At, Cohort: periodStart(entry.At, run.report.Period == "week"), Breakdown: breakdown,
			})
		}
	}
	return run, nil
}

func (run retentionRun) checkCohorts(ctx context.Context, store Store) error {
	for _, cohort := range run.liveCohorts {
		if err := checkLiveAnalyticsCohort(ctx, store, cohort); err != nil {
			return err
		}
	}
	return nil
}

func (run retentionRun) countEligible(tally *retentionTally, cohort, now time.Time) {
	tally.units++
	for index := range tally.eligible {
		if !run.periodEnded(cohort, index+1, now) {
			break
		}
		tally.eligible[index]++
	}
}

func compareLiveRetention(run retentionRun, returns []state.AnalyticsReturnRow, now time.Time) api.InsightRetention {
	out := run.report
	tallies := make(map[string]*retentionTally, len(run.liveCohorts))
	for _, cohort := range run.liveCohorts {
		tallies[cohort.Key] = &retentionTally{eligible: make([]int64, out.Periods), returned: make([]int64, out.Periods)}
	}
	for _, unit := range run.units {
		run.countEligible(tallies[unit.Breakdown], unit.Cohort, now)
	}
	for _, row := range returns {
		if tally := tallies[row.Breakdown]; tally != nil && row.Period >= 1 && row.Period <= out.Periods && run.periodEnded(row.Cohort, row.Period, now) {
			tally.returned[row.Period-1] += row.Units
		}
	}
	baseline := run.liveCohorts[1]
	out.Cohorts = []api.InsightRetentionRow{}
	out.Overall = tallies[out.Cohort.Key].row(out.Periods)
	out.Comparison = &api.InsightRetentionComparison{
		From: out.From, Until: out.Until, AsOf: *out.AsOf, Period: out.Period, Periods: out.Periods,
		Primary: out.Overall, Baseline: tallies[baseline.Key].row(out.Periods), Truncated: out.Truncated,
		PrimaryCohort: out.Cohort, BaselineCohort: liveAnalyticsCohortInfo(baseline),
	}
	return out
}
