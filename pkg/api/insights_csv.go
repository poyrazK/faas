package api

import (
	"encoding/csv"
	"io"
	"strconv"
	"time"
)

// WriteSavedInsightCSV writes a saved insight's result as CSV: one row per point of an
// events series, per step of a funnel (and of each breakdown), and per
// period of each retention row.
func WriteSavedInsightCSV(w io.Writer, res SavedInsightResult) error {
	cw := csv.NewWriter(w)
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	d := func(v int64) string { return strconv.FormatInt(v, 10) }
	switch {
	case res.PeriodComparison != nil:
		_ = cw.Write([]string{"period", "start", "event", "events", "units", "value"})
		write := func(period string, series InsightEventSeries) {
			for _, p := range series.Points {
				_ = cw.Write([]string{period, p.Start.UTC().Format(time.RFC3339), series.Event, d(p.Events), d(p.Units), d(p.Value)})
			}
		}
		for _, side := range []struct {
			name string
			data InsightTrendPeriodSeries
		}{
			{"current", res.PeriodComparison.Current},
			{"previous", res.PeriodComparison.Previous},
		} {
			write(side.name, side.data.Events)
			if side.data.ComparisonEvents != nil {
				write(side.name, *side.data.ComparisonEvents)
			}
		}
	case res.Events != nil:
		_ = cw.Write([]string{"start", "breakdown", "events", "units", "value"})
		write := func(series *InsightEventSeries) {
			for _, p := range series.Points {
				breakdown := p.Breakdown
				if res.ComparisonEvents != nil {
					if res.Events.Event != res.ComparisonEvents.Event {
						breakdown = series.Event
					} else if series.Cohort != nil {
						breakdown = series.Cohort.Key
					}
				}
				_ = cw.Write([]string{p.Start.UTC().Format(time.RFC3339), breakdown, d(p.Events), d(p.Units), d(p.Value)})
			}
		}
		write(res.Events)
		if res.ComparisonEvents != nil {
			write(res.ComparisonEvents)
		}
	case res.Funnel != nil:
		_ = cw.Write([]string{"breakdown", "step", "event", "units", "conversion_from_first", "conversion_from_previous"})
		primary := InsightFunnelBreakdown{Steps: res.Funnel.Steps}
		if res.Funnel.Cohort != nil {
			primary.Value = res.Funnel.Cohort.Key
		}
		rows := append([]InsightFunnelBreakdown{primary}, res.Funnel.Breakdowns...)
		if other := res.Funnel.Comparison; other != nil {
			rows = append(rows, InsightFunnelBreakdown{Value: other.Cohort.Key, Steps: other.Steps})
		}
		for _, b := range rows {
			for i, s := range b.Steps {
				_ = cw.Write([]string{b.Value, strconv.Itoa(i + 1), s.Event, d(s.Units), f(s.ConversionFromFirst), f(s.ConversionFromPrev)})
			}
		}
	case res.Retention != nil:
		_ = cw.Write([]string{"cohort", "breakdown", "period", "eligible", "returned", "rate"})
		write := func(cohort string, r InsightRetentionRow) {
			for i := range r.Rates {
				var eligible, returned int64
				if i < len(r.Eligible) {
					eligible = r.Eligible[i]
				}
				if i < len(r.Returned) {
					returned = r.Returned[i]
				}
				_ = cw.Write([]string{cohort, r.Value, strconv.Itoa(i + 1), d(eligible), d(returned), f(r.Rates[i])})
			}
		}
		cohort := "overall"
		if res.Retention.Cohort != nil {
			cohort = res.Retention.Cohort.Key
		}
		write(cohort, res.Retention.Overall)
		if comparison := res.Retention.Comparison; comparison != nil && comparison.BaselineCohort != nil {
			write(comparison.BaselineCohort.Key, comparison.Baseline)
		}
		for _, r := range res.Retention.Cohorts {
			cohort := ""
			if r.Start != nil {
				cohort = r.Start.UTC().Format(time.RFC3339)
			}
			write(cohort, r)
		}
		for _, r := range res.Retention.Breakdowns {
			write("overall", r)
		}
	}
	cw.Flush()
	return cw.Error()
}
