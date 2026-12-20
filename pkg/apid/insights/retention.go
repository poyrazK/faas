package insights

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// DefaultRetentionPeriods is a retention query's periods when the request
// sets none.
const DefaultRetentionPeriods = 7

// RetentionQuery is a retention request for one environment, evaluated at
// Now: a period counts only for units whose period has ended by then.
type RetentionQuery struct {
	EnvironmentID     string
	Request           api.InsightRetentionRequest
	Range             Range
	Now               time.Time
	FlagAtEntry       bool // use only the start event's flag for rollout attribution
	cohortRefreshedAt *time.Time
	segmentProperty   string // keep entry values for joint grouping across alert cohorts
}

// periodStart is the UTC start of the day or ISO week holding t.
func periodStart(t time.Time, week bool) time.Time {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if week {
		d = d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
	}
	return d
}

type retentionTally struct {
	units              int64
	eligible, returned []int64
}

func (t *retentionTally) row(periods int) api.InsightRetentionRow {
	r := api.InsightRetentionRow{Units: t.units, Eligible: []int64{}, Returned: []int64{}, Rates: []float64{}}
	for k := 0; k < periods && t.eligible[k] > 0; k++ {
		r.Eligible = append(r.Eligible, t.eligible[k])
		r.Returned = append(r.Returned, t.returned[k])
		r.Rates = append(r.Rates, float64(t.returned[k])/float64(t.eligible[k]))
	}
	return r
}

type retentionRun struct {
	report      api.InsightRetention
	units       []state.AnalyticsCohortUnit
	period      time.Duration
	returnMatch state.AnalyticsMatch
	liveCohorts []*state.AnalyticsCohort
}

func (r retentionRun) periodWindow(cohort time.Time, period int) (time.Time, time.Time) {
	from := cohort.Add(time.Duration(period) * r.period)
	return from, from.Add(r.period)
}

func (r retentionRun) periodEnded(cohort time.Time, period int, now time.Time) bool {
	_, until := r.periodWindow(cohort, period)
	return !until.After(now)
}

// prepareRetention defines the same population and grouping for reports and account drill-down.
func prepareRetention(ctx context.Context, store Store, q RetentionQuery) (retentionRun, error) {
	req := q.Request
	unit, err := Unit(req.Unit)
	if err != nil {
		return retentionRun{}, err
	}
	if err := validUnitStep(req.Start, unit); err != nil {
		return retentionRun{}, err
	}
	if err := validUnitStep(req.Return, unit); err != nil {
		return retentionRun{}, err
	}
	by, err := ParseUnitBreakdown(req.By, unit)
	if err != nil {
		return retentionRun{}, err
	}
	week := false
	period := 24 * time.Hour
	switch req.Period {
	case "", "day":
		req.Period = "day"
	case "week":
		week, period = true, 7*24*time.Hour
	default:
		return retentionRun{}, invalid("period is day or week")
	}
	periods := req.Periods
	if periods == 0 {
		periods = DefaultRetentionPeriods
	}
	if periods < 1 || periods > api.AnalyticsRetentionMaxPeriods {
		return retentionRun{}, invalid("periods is 1 to %d", api.AnalyticsRetentionMaxPeriods)
	}
	if err := validLiveRetentionCohorts(req, unit); err != nil {
		return retentionRun{}, err
	}
	out := api.InsightRetention{Unit: unit, Period: req.Period, Periods: periods, By: byString(by), From: q.Range.From, Until: q.Range.Until}
	returnMatch := state.AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: req.Return.Event, Properties: req.Return.Where}
	if req.Cohort != "" {
		return prepareLiveRetention(ctx, store, q, retentionRun{report: out, period: period, returnMatch: returnMatch})
	}
	entries, err := retentionEntries(ctx, store, q, unit)
	if err != nil {
		return retentionRun{}, err
	}
	if len(entries) > api.AnalyticsQueryMaxUnits {
		entries, out.Truncated = entries[:api.AnalyticsQueryMaxUnits], true
	}
	if q.segmentProperty != "" {
		units := make([]state.AnalyticsCohortUnit, 0, len(entries))
		for _, e := range entries {
			units = append(units, state.AnalyticsCohortUnit{Unit: e.Unit, FirstAt: e.At, Cohort: periodStart(e.At, week), Breakdown: retentionEntrySegment(e, q.segmentProperty)})
		}
		return retentionRun{report: out, units: units, period: period, returnMatch: returnMatch}, nil
	}
	var breakdowns map[string]string
	if q.FlagAtEntry && by.Kind == "flag" {
		breakdowns = make(map[string]string, len(entries))
		for _, e := range entries {
			value, ok := e.Flags[by.Key]
			if !ok {
				value = api.InsightsNone
			}
			breakdowns[e.Unit.Key()] = value
		}
	} else {
		breakdowns, err = unitBreakdowns(ctx, store, q.EnvironmentID, unit, by, entries, q.Range)
		if err != nil {
			return retentionRun{}, err
		}
	}
	weight := map[string]int64{}
	for _, v := range breakdowns {
		weight[v]++
	}
	top := topValues(weight)
	units := make([]state.AnalyticsCohortUnit, 0, len(entries))
	for _, e := range entries {
		units = append(units, state.AnalyticsCohortUnit{Unit: e.Unit, FirstAt: e.At, Cohort: periodStart(e.At, week), Breakdown: top[breakdowns[e.Unit.Key()]]})
	}
	return retentionRun{
		report: out, units: units, period: period,
		returnMatch: returnMatch,
	}, nil
}

func retentionCohortID(id, unit string) (string, error) {
	if id == "" {
		return "", nil
	}
	if unit != state.AnalyticsUnitCustomer {
		return "", invalid("a saved account cohort requires customer units")
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", invalid("cohort_id must be a saved account cohort UUID")
	}
	return parsed.String(), nil
}

// CompareRetention applies the same entry range and completed-period cutoff
// to two distinct saved account cohorts.
func CompareRetention(ctx context.Context, store Store, q RetentionQuery, baselineID string) (api.InsightRetentionComparison, error) {
	if q.Request.Cohort != "" || q.Request.ComparisonCohort != "" {
		return api.InsightRetentionComparison{}, invalid("this comparison requires saved account cohort IDs")
	}
	unit, err := Unit(q.Request.Unit)
	if err != nil {
		return api.InsightRetentionComparison{}, err
	}
	primary, err := retentionCohortID(q.Request.CohortID, unit)
	if err != nil {
		return api.InsightRetentionComparison{}, err
	}
	baseline, err := retentionCohortID(baselineID, unit)
	if err != nil {
		return api.InsightRetentionComparison{}, err
	}
	if primary == "" || baseline == "" || primary == baseline {
		return api.InsightRetentionComparison{}, invalid("select two different saved account cohorts")
	}
	// The comparison exposes overall counts, so it needs no breakdown query.
	q.Request.By, q.Request.CohortID = "", primary
	first, err := Retention(ctx, store, q)
	if err != nil {
		return api.InsightRetentionComparison{}, err
	}
	q.Request.CohortID = baseline
	second, err := Retention(ctx, store, q)
	if err != nil {
		return api.InsightRetentionComparison{}, err
	}
	return api.InsightRetentionComparison{
		From: first.From, Until: first.Until, AsOf: q.Now.UTC(), Period: first.Period, Periods: first.Periods,
		Primary: first.Overall, Baseline: second.Overall, Truncated: first.Truncated || second.Truncated,
	}, nil
}

func retentionEntries(ctx context.Context, store Store, q RetentionQuery, unit string) ([]state.AnalyticsEntry, error) {
	req := q.Request
	match := state.AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: req.Start.Event,
		From: q.Range.From, Until: q.Range.Until, Properties: req.Start.Where}
	id, err := retentionCohortID(req.CohortID, unit)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return store.AnalyticsEntries(ctx, match, unit, api.AnalyticsQueryMaxUnits+1)
	}
	cohorts, ok := store.(state.SavedAccountCohortEntries)
	if !ok {
		return nil, errors.New("saved account cohort entries unavailable")
	}
	entries, err := cohorts.AnalyticsEntriesFromSavedCohort(ctx, match, id, api.AnalyticsQueryMaxUnits+1)
	if errors.Is(err, state.ErrNotFound) {
		return nil, invalid("the saved account cohort was not found in this environment")
	}
	return entries, err
}

// Retention counts, per cohort of first start events, the units that sent
// the return event in each following period (ADR 20261117084505 §3).
func Retention(ctx context.Context, store Store, q RetentionQuery) (api.InsightRetention, error) {
	run, err := prepareRetention(ctx, store, q)
	if err != nil {
		return api.InsightRetention{}, err
	}
	return run.measure(ctx, store, q.Now)
}

func (run retentionRun) measure(ctx context.Context, store Store, now time.Time) (api.InsightRetention, error) {
	out, units := run.report, run.units
	periods := out.Periods
	returns, err := store.AnalyticsReturns(ctx, run.returnMatch, out.Unit, units, run.period, periods)
	if err != nil {
		return api.InsightRetention{}, err
	}
	if err := run.checkCohorts(ctx, store); err != nil {
		return api.InsightRetention{}, err
	}
	if len(run.liveCohorts) == 2 {
		return compareLiveRetention(run, returns, now), nil
	}
	newTally := func() *retentionTally {
		return &retentionTally{eligible: make([]int64, periods), returned: make([]int64, periods)}
	}
	overall := newTally()
	cohorts := map[time.Time]*retentionTally{}
	values := map[string]*retentionTally{}
	for _, u := range units {
		for _, t := range []*retentionTally{overall, tallyFor(cohorts, u.Cohort, newTally), tallyFor(values, u.Breakdown, newTally)} {
			run.countEligible(t, u.Cohort, now)
		}
	}
	for _, r := range returns {
		if r.Period < 1 || r.Period > periods || !run.periodEnded(r.Cohort, r.Period, now) {
			continue
		}
		for _, t := range []*retentionTally{overall, cohorts[r.Cohort], values[r.Breakdown]} {
			if t != nil {
				t.returned[r.Period-1] += r.Units
			}
		}
	}
	out.Overall = overall.row(periods)
	starts := make([]time.Time, 0, len(cohorts))
	for s := range cohorts {
		starts = append(starts, s)
	}
	slices.SortFunc(starts, func(a, b time.Time) int { return a.Compare(b) })
	out.Cohorts = make([]api.InsightRetentionRow, 0, len(starts))
	for _, s := range starts {
		row := cohorts[s].row(periods)
		start := s
		row.Start = &start
		out.Cohorts = append(out.Cohorts, row)
	}
	if out.By == "" {
		return out, nil
	}
	names := make([]string, 0, len(values))
	for v := range values {
		names = append(names, v)
	}
	slices.SortFunc(names, func(a, b string) int {
		if values[a].units != values[b].units {
			if values[a].units > values[b].units {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, v := range names {
		row := values[v].row(periods)
		row.Value = v
		out.Breakdowns = append(out.Breakdowns, row)
	}
	return out, nil
}

func tallyFor[K comparable](m map[K]*retentionTally, k K, mk func() *retentionTally) *retentionTally {
	t := m[k]
	if t == nil {
		t = mk()
		m[k] = t
	}
	return t
}

// RequestsQuery reads request telemetry by flag value.
type RequestsQuery struct {
	AccountID, ProjectID, EnvironmentSlug string
	Flag                                  string
	ConfigVersion                         int64
	Range                                 Range
}

// Requests reports requests, server errors and p95 latency per value of one
// flag, from request telemetry.
func Requests(ctx context.Context, store Store, q RequestsQuery) (api.InsightRequests, error) {
	if !flags.ValidKey(q.Flag) {
		return api.InsightRequests{}, invalid("flag is a flag key")
	}
	rows, err := store.AnalyticsRequestsByFlag(ctx, state.AnalyticsRequestsQuery{AccountID: q.AccountID, ProjectID: q.ProjectID,
		EnvironmentSlug: q.EnvironmentSlug, Flag: q.Flag, ConfigVersion: q.ConfigVersion, From: q.Range.From, Until: q.Range.Until})
	if err != nil {
		return api.InsightRequests{}, err
	}
	type acc struct {
		requests, errors int64
		hist             map[int]int64
	}
	byValue := map[string]*acc{}
	weight := map[string]int64{}
	for _, r := range rows {
		weight[r.Value] += r.Requests
	}
	top := topValues(weight)
	for _, r := range rows {
		v := top[r.Value]
		a := byValue[v]
		if a == nil {
			a = &acc{hist: map[int]int64{}}
			byValue[v] = a
		}
		a.requests += r.Requests
		a.errors += r.Errors
		a.hist[r.Bucket] += r.Requests
	}
	out := api.InsightRequests{Flag: q.Flag, From: q.Range.From, Until: q.Range.Until, Variants: []api.InsightRequestVariant{}}
	for v, a := range byValue {
		iv := api.InsightRequestVariant{Value: v, Requests: a.requests, ServerErrors: a.errors, P95MS: flags.HistogramQuantile(a.hist, 0.95)}
		if a.requests > 0 {
			iv.ServerErrorRate = float64(a.errors) / float64(a.requests)
		}
		out.Variants = append(out.Variants, iv)
	}
	slices.SortFunc(out.Variants, func(a, b api.InsightRequestVariant) int {
		if a.Requests != b.Requests {
			if a.Requests > b.Requests {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Value, b.Value)
	})
	return out, nil
}
