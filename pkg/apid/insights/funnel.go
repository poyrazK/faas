package insights

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// DefaultFunnelWindow is a funnel's conversion window when the request sets
// none.
const DefaultFunnelWindow = api.AnalyticsFunnelDefaultWindow

// FunnelQuery is a validated-on-run funnel request for one environment.
type FunnelQuery struct {
	EnvironmentID        string
	Request              api.InsightFunnelRequest
	Range                Range
	cohortRefreshedAt    *time.Time
	fullConversionWindow bool
	entryProperty        string
}

// FunnelWindow is the conversion window a funnel request asks for.
func FunnelWindow(s string) (time.Duration, error) { return funnelWindow(s) }

func funnelWindow(s string) (time.Duration, error) {
	if s == "" {
		return DefaultFunnelWindow, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < api.AnalyticsFunnelMinWindow || d > api.AnalyticsFunnelMaxWindow {
		return 0, invalid("window is a duration from %s to %s", api.AnalyticsFunnelMinWindow, api.AnalyticsFunnelMaxWindow)
	}
	return d, nil
}

type funnelUnit struct {
	ref       state.AnalyticsUnitRef
	first     time.Time
	prev      time.Time
	breakdown string
	matches   []time.Time
}

// Funnel counts the units that completed each step in order within the
// window of their first step (ADR 20261117084505 §3).
func Funnel(ctx context.Context, store Store, q FunnelQuery) (api.InsightFunnel, error) {
	run, err := runFunnel(ctx, store, q, false)
	if err != nil {
		return api.InsightFunnel{}, err
	}
	return run.result(q.Request.Steps), nil
}

func (run funnelRun) result(steps []api.InsightStepRequest) api.InsightFunnel {
	out, counts := run.report, run.counts
	out.Steps = funnelSteps(steps, func(index int) int64 {
		var n int64
		for _, c := range counts[index] {
			n += c
		}
		return n
	})
	for i, timing := range run.timing {
		out.Steps[i].Timing = timing
	}
	if out.Comparison != nil {
		out.Comparison.Steps = funnelSteps(steps, func(index int) int64 { return run.comparisonCounts[index] })
		for i, timing := range run.comparisonTiming {
			out.Comparison.Steps[i].Timing = timing
		}
	}
	if out.By == "" {
		return out
	}
	top := topValues(counts[0])
	merged := make([]map[string]int64, len(counts))
	for i, m := range counts {
		merged[i] = map[string]int64{}
		for v, c := range m {
			merged[i][top[v]] += c
		}
	}
	values := make([]string, 0, len(merged[0]))
	for v := range merged[0] {
		values = append(values, v)
	}
	slices.SortFunc(values, func(a, b string) int {
		if merged[0][a] != merged[0][b] {
			if merged[0][a] > merged[0][b] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, v := range values {
		out.Breakdowns = append(out.Breakdowns, api.InsightFunnelBreakdown{Value: v,
			Steps: funnelSteps(steps, func(index int) int64 { return merged[index][v] })})
	}
	return out
}

type funnelRun struct {
	report           api.InsightFunnel
	window           time.Duration
	counts           []map[string]int64
	traced           []*funnelUnit
	comparisonCounts []int64
	timing           []*api.InsightFunnelStepTiming
	comparisonTiming []*api.InsightFunnelStepTiming
}

// runFunnel matches the same ordered events for reporting and account drill-down.
// Aggregate queries do not retain the individual timelines.
func runFunnel(ctx context.Context, store Store, q FunnelQuery, trace bool) (funnelRun, error) {
	req := q.Request
	if n := len(req.Steps); n < api.AnalyticsFunnelMinSteps || n > api.AnalyticsFunnelMaxSteps {
		return funnelRun{}, invalid("a funnel has %d to %d steps", api.AnalyticsFunnelMinSteps, api.AnalyticsFunnelMaxSteps)
	}
	unit, err := Unit(req.Unit)
	if err != nil {
		return funnelRun{}, err
	}
	for _, s := range req.Steps {
		if err := validUnitStep(s, unit); err != nil {
			return funnelRun{}, err
		}
	}
	window, err := funnelWindow(req.Window)
	if err != nil {
		return funnelRun{}, err
	}
	by, err := ParseUnitBreakdown(req.By, unit)
	if err != nil {
		return funnelRun{}, err
	}
	if err := validFunnelCohorts(req); err != nil {
		return funnelRun{}, err
	}
	if q.entryProperty != "" && (!ValidPropertyKey(q.entryProperty) || req.By != "") {
		return funnelRun{}, invalid("choose one valid entry property without a second breakdown")
	}
	first := req.Steps[0]
	match := state.AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: first.Event,
		From: q.Range.From, Until: q.Range.Until, Properties: first.Where}
	entrants, err := loadFunnelEntrants(ctx, store, q, match, unit)
	if err != nil {
		return funnelRun{}, err
	}
	out := api.InsightFunnel{Unit: unit, Window: window.String(), By: byString(by), From: q.Range.From, Until: q.Range.Until, Truncated: entrants.truncated}
	if entrants.primary != nil {
		out.Cohort = liveAnalyticsCohortInfo(entrants.primary)
	}
	var comparisonCounts []int64
	if entrants.comparison != nil {
		out.Comparison = &api.InsightFunnelCohortComparison{
			Cohort: *liveAnalyticsCohortInfo(entrants.comparison), Truncated: entrants.comparisonTruncated,
		}
		comparisonCounts = make([]int64, len(req.Steps))
	}
	var breakdowns map[string]string
	if by.Kind != "" {
		breakdowns, err = unitBreakdowns(ctx, store, q.EnvironmentID, unit, by, entrants.entries, q.Range)
		if err != nil {
			return funnelRun{}, err
		}
	}
	alive := make([]*funnelUnit, 0, len(entrants.entries))
	for _, e := range entrants.entries {
		u := &funnelUnit{ref: e.Unit, first: e.At, prev: e.At, breakdown: breakdowns[e.Unit.Key()]}
		if q.entryProperty != "" {
			if value, ok := e.Properties[q.entryProperty]; ok {
				u.breakdown = encodeSegmentValue(value)
			}
		}
		if trace {
			u.matches = make([]time.Time, 1, len(req.Steps))
			u.matches[0] = e.At
		}
		alive = append(alive, u)
	}
	var traced []*funnelUnit
	if trace {
		// The traversal compacts alive in place as units miss steps.
		traced = slices.Clone(alive)
	}
	var timing, comparisonTiming []*api.InsightFunnelStepTiming
	var elapsed, comparisonElapsed []time.Duration
	if !trace {
		timing = make([]*api.InsightFunnelStepTiming, len(req.Steps))
		if entrants.comparison != nil {
			comparisonTiming = make([]*api.InsightFunnelStepTiming, len(req.Steps))
		}
	}
	// counts[step][breakdown] is the units that completed the step.
	counts := make([]map[string]int64, len(req.Steps))
	tally := func(step int) {
		counts[step] = map[string]int64{}
		for _, u := range alive {
			if entrants.comparison == nil || entrants.primaryIDs[u.ref.CustomerID] {
				counts[step][u.breakdown]++
			}
			if entrants.comparisonIDs[u.ref.CustomerID] {
				comparisonCounts[step]++
			}
		}
	}
	tally(0)
	for i := 1; i < len(req.Steps) && len(alive) > 0; i++ {
		steps := make([]state.AnalyticsStep, 0, len(alive))
		for _, u := range alive {
			deadline := u.first.Add(window)
			if !q.fullConversionWindow && entrants.primary != nil && !deadline.Before(q.Range.Until) {
				deadline = q.Range.Until.Add(-time.Nanosecond)
			}
			steps = append(steps, state.AnalyticsStep{Unit: u.ref, After: u.prev, Deadline: deadline})
		}
		s := req.Steps[i]
		found, err := store.AnalyticsNextSteps(ctx, state.AnalyticsMatch{EnvironmentID: q.EnvironmentID, Name: s.Event, Properties: s.Where}, unit, steps)
		if err != nil {
			return funnelRun{}, err
		}
		next := alive[:0]
		elapsed, comparisonElapsed = elapsed[:0], comparisonElapsed[:0]
		for _, u := range alive {
			if at, ok := found[u.ref.Key()]; ok {
				if trace {
					u.matches = append(u.matches, at)
				} else {
					transition := at.Sub(u.prev)
					if entrants.comparison == nil || entrants.primaryIDs[u.ref.CustomerID] {
						elapsed = append(elapsed, transition)
					}
					if entrants.comparisonIDs[u.ref.CustomerID] {
						comparisonElapsed = append(comparisonElapsed, transition)
					}
				}
				u.prev = at
				next = append(next, u)
			}
		}
		alive = next
		tally(i)
		if !trace {
			timing[i] = summarizeFunnelTiming(elapsed)
			if comparisonTiming != nil {
				comparisonTiming[i] = summarizeFunnelTiming(comparisonElapsed)
			}
		}
	}
	for i := range counts {
		if counts[i] == nil {
			counts[i] = map[string]int64{}
		}
	}
	for _, cohort := range []*state.AnalyticsCohort{entrants.primary, entrants.comparison} {
		if err := checkLiveAnalyticsCohort(ctx, store, cohort); err != nil {
			return funnelRun{}, err
		}
	}
	return funnelRun{report: out, window: window, counts: counts, traced: traced, comparisonCounts: comparisonCounts,
		timing: timing, comparisonTiming: comparisonTiming}, nil
}

func durationMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func summarizeFunnelTiming(elapsed []time.Duration) *api.InsightFunnelStepTiming {
	n := len(elapsed)
	if n == 0 {
		return nil
	}
	slices.Sort(elapsed)
	return &api.InsightFunnelStepTiming{
		Samples: int64(n),
		P50MS:   (durationMS(elapsed[(n-1)/2]) + durationMS(elapsed[n/2])) / 2,
		P90MS:   durationMS(elapsed[n-n/10-1]), // Nearest rank: ceil(0.9*n).
	}
}

func funnelSteps(steps []api.InsightStepRequest, pick func(int) int64) []api.InsightFunnelStep {
	out := make([]api.InsightFunnelStep, 0, len(steps))
	var firstN, prevN int64
	for i, s := range steps {
		n := pick(i)
		st := api.InsightFunnelStep{Event: s.Event, Units: n}
		if i == 0 {
			firstN, prevN = n, n
		}
		if firstN > 0 {
			st.ConversionFromFirst = float64(n) / float64(firstN)
		}
		if prevN > 0 {
			st.ConversionFromPrev = float64(n) / float64(prevN)
		}
		prevN = n
		out = append(out, st)
	}
	return out
}
