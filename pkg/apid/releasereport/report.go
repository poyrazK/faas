// Package releasereport counts production releases, the ones that had to be
// taken back and how long that took (ADR-20261225200000).
package releasereport

import (
	"cmp"
	"math"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Build sums outcomes over the days before until and the same days before
// those.
func Build(app string, outcomes []state.ReleaseOutcome, until time.Time, days int) api.ReleaseReport {
	from := until.AddDate(0, 0, -days)
	out := api.ReleaseReport{App: app, Days: days, From: from, Until: until, Apps: []api.ReleaseReportApp{}}
	var total periods
	apps := map[string]*periods{}
	for _, o := range outcomes {
		if apps[o.App] == nil {
			apps[o.App] = &periods{}
		}
		apps[o.App].add(o, from)
		total.add(o, from)
	}
	out.Current, out.Previous = total.current.sum(days), total.previous.sum(days)
	for name, p := range apps {
		out.Apps = append(out.Apps, api.ReleaseReportApp{App: name, Current: p.current.sum(days), Previous: p.previous.sum(days)})
	}
	slices.SortFunc(out.Apps, func(a, b api.ReleaseReportApp) int {
		return cmp.Or(cmp.Compare(b.Current.Releases, a.Current.Releases), cmp.Compare(b.Previous.Releases, a.Previous.Releases), cmp.Compare(a.App, b.App))
	})
	return out
}

type periods struct{ current, previous tally }

func (p *periods) add(o state.ReleaseOutcome, from time.Time) {
	t := &p.current
	if o.StartedAt.Before(from) {
		t = &p.previous
	}
	t.releases++
	if o.FailedAt != nil {
		t.recoveries = append(t.recoveries, o.FailedAt.Sub(o.StartedAt))
	}
}

type tally struct {
	releases   int
	recoveries []time.Duration
}

func (t tally) sum(days int) api.ReleaseReportPeriod {
	out := api.ReleaseReportPeriod{Releases: t.releases, Failed: len(t.recoveries), ReleasesPerWeek: tenth(float64(t.releases) * 7 / float64(days))}
	if t.releases > 0 {
		percent := tenth(float64(out.Failed) * 100 / float64(t.releases))
		out.FailurePercent = &percent
	}
	if n := len(t.recoveries); n > 0 {
		slices.Sort(t.recoveries)
		seconds := int64(((t.recoveries[(n-1)/2] + t.recoveries[n/2]) / 2).Round(time.Second) / time.Second)
		out.RecoverySeconds = &seconds
	}
	return out
}

func tenth(v float64) float64 { return math.Round(v*10) / 10 }
