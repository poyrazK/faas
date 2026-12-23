package apistatus

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Window is the status of a span of time (ADR-20261209184217 §2).
type Window struct {
	Start time.Time
	End   time.Time
	// Calls counts every consumer call; Counted leaves out the refusals the
	// gateway authored (the platform working, not failing).
	Calls   int64
	Counted int64
	// AppErrors are 5xx the guest returned; PlatformErrors 5xx it never
	// began to answer.
	AppErrors      int64
	PlatformErrors int64
	Refusals       int64
	// Enough reports at least api.APIStatusMinDailyCalls counted calls per
	// day of the window; the percentages below are meaningful only then.
	Enough bool
	// MaintenanceHours counts the clock hours of the window that overlap a
	// readiness maintenance window; their calls are left out of
	// availability (ADR-20261209184217 §2).
	MaintenanceHours int
	// AvailabilityPercent = 100 × (1 − PlatformErrors / Counted) over the
	// hours outside maintenance; 100 when every counted call fell inside it.
	AvailabilityPercent float64
	// ErrorPercent = 100 × (AppErrors + PlatformErrors) / Counted.
	ErrorPercent float64
	// Latency of answered calls; zero when none were answered.
	P50MS        int
	P95MS        int
	LatencyMaxMS int
}

// Summary is an app's status over [Start, End): the whole span and each
// UTC day in it, oldest first.
type Summary struct {
	Window
	Days []Window
}

// Summarize sums hours (any order) into a Summary of the UTC days that
// [since, until) covers. Hours outside it are ignored; hours that overlap
// maint count toward everything but availability.
func Summarize(hours []state.APIStatusHour, maint []state.APIStatusMaintenance, since, until time.Time) Summary {
	since, until = since.UTC().Truncate(24*time.Hour), until.UTC()
	if !until.After(since) {
		return Summary{Window: Window{Start: since, End: since}}
	}
	nDays := int((until.Sub(since) + 24*time.Hour - 1) / (24 * time.Hour))
	days := make([]acc, nDays)
	var all acc
	for _, h := range hours {
		t := h.HourStart.UTC()
		if t.Before(since) || !t.Before(until) {
			continue
		}
		i := int(t.Sub(since) / (24 * time.Hour))
		inMaint := inMaintenance(maint, t)
		days[i].add(h, inMaint)
		all.add(h, inMaint)
	}
	for t := since.Truncate(time.Hour); t.Before(until); t = t.Add(time.Hour) {
		if inMaintenance(maint, t) {
			days[int(t.Sub(since)/(24*time.Hour))].maintHours++
			all.maintHours++
		}
	}
	out := Summary{Window: all.window(since, until, nDays), Days: make([]Window, nDays)}
	for i := range days {
		start := since.Add(time.Duration(i) * 24 * time.Hour)
		end := start.Add(24 * time.Hour)
		if end.After(until) {
			end = until
		}
		out.Days[i] = days[i].window(start, end, 1)
	}
	return out
}

// inMaintenance reports whether the clock hour starting at t overlaps a
// maintenance span.
func inMaintenance(maint []state.APIStatusMaintenance, t time.Time) bool {
	end := t.Add(time.Hour)
	for _, m := range maint {
		if m.Start.Before(end) && m.End.After(t) {
			return true
		}
	}
	return false
}

// acc sums hours.
type acc struct {
	calls, appErrors, platformErrors, refusals int64
	// maintCounted and maintPlatformErrors are the part of the sums that
	// fell in maintenance hours.
	maintCounted, maintPlatformErrors int64
	maintHours                        int
	hist                              []int64
	maxMS                             int32
}

func (a *acc) add(h state.APIStatusHour, inMaint bool) {
	if inMaint {
		a.maintCounted += max(h.Calls-h.Refusals, 0)
		a.maintPlatformErrors += h.PlatformErrors
	}
	a.calls += h.Calls
	a.appErrors += h.AppErrors
	a.platformErrors += h.PlatformErrors
	a.refusals += h.Refusals
	if a.hist == nil {
		a.hist = make([]int64, api.RequestAnalyticsLatencyBuckets)
	}
	for i, c := range h.LatencyHist {
		if i < len(a.hist) {
			a.hist[i] += c
		}
	}
	a.maxMS = max(a.maxMS, h.LatencyMaxMS)
}

func (a acc) window(start, end time.Time, days int) Window {
	w := Window{Start: start, End: end, Calls: a.calls, AppErrors: a.appErrors,
		PlatformErrors: a.platformErrors, Refusals: a.refusals, LatencyMaxMS: int(a.maxMS),
		MaintenanceHours: a.maintHours}
	w.Counted = max(a.calls-a.refusals, 0)
	w.Enough = days > 0 && w.Counted >= int64(days)*api.APIStatusMinDailyCalls
	if w.Counted > 0 {
		w.AvailabilityPercent = 100
		if outside := w.Counted - a.maintCounted; outside > 0 {
			w.AvailabilityPercent = 100 * (1 - float64(a.platformErrors-a.maintPlatformErrors)/float64(outside))
		}
		w.ErrorPercent = 100 * float64(a.appErrors+a.platformErrors) / float64(w.Counted)
	}
	if a.hist != nil {
		w.P50MS = state.RequestAnalyticsHistPercentile(a.hist, a.maxMS, 0.50)
		w.P95MS = state.RequestAnalyticsHistPercentile(a.hist, a.maxMS, 0.95)
	}
	return w
}
