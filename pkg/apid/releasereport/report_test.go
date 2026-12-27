package releasereport

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225200000
func TestBuildComparesTwoPeriods(t *testing.T) {
	until := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	release := func(app string, daysAgo int, failedAfter time.Duration) state.ReleaseOutcome {
		o := state.ReleaseOutcome{App: app, StartedAt: until.AddDate(0, 0, -daysAgo)}
		if failedAfter > 0 {
			at := o.StartedAt.Add(failedAfter)
			o.FailedAt = &at
		}
		return o
	}
	got := Build("", []state.ReleaseOutcome{
		release("web", 1, 0), release("web", 2, 2*time.Minute), release("web", 3, 10*time.Minute), release("api", 14, 0),
		release("api", 15, 0), release("old", 20, 30*time.Second),
	}, until, 14)
	c, p := got.Current, got.Previous
	if c.Releases != 4 || c.Failed != 2 || c.ReleasesPerWeek != 2 || *c.FailurePercent != 50 || *c.RecoverySeconds != 360 {
		t.Errorf("current = %+v", c)
	}
	if p.Releases != 2 || p.Failed != 1 || *p.RecoverySeconds != 30 || p.ReleasesPerWeek != 1 {
		t.Errorf("previous = %+v", p)
	}
	if len(got.Apps) != 3 || got.Apps[0].App != "web" || got.Apps[2].App != "old" || got.Apps[2].Current.FailurePercent != nil {
		t.Errorf("apps = %+v", got.Apps)
	}
	if empty := Build("web", nil, until, 7); empty.Apps == nil || empty.Current.FailurePercent != nil || empty.Current.RecoverySeconds != nil {
		t.Errorf("empty report = %+v", empty)
	}
}
