// adr: 20261107122928 — amendment 10: alert rules on the GB-hours a week an
// app would bill less by sleeping while idle or running at its suggested
// smaller ram_mb.
package alerts

import (
	"context"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apphealth"
	"github.com/onebox-faas/faas/pkg/state"
)

type idleSavingEntry struct {
	at      time.Time
	ramMB   int
	savings apphealth.Savings
}

// observeIdleSaving reports the rule app's weekly saving in GB-hours, to one
// decimal. It degrades while the evidence cannot tell: too few resource
// minutes, a worker's sleep saving, unread memory pressure.
func (e *Evaluator) observeIdleSaving(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	if rule.AppID == "" {
		return 0, false, skipDegraded
	}
	app, err := e.store.AppByID(ctx, rule.AppID)
	if err != nil {
		e.log.Warn("alerts: idle saving app", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	s := e.idleSaving(ctx, app)
	var (
		v     float64
		known bool
	)
	switch rule.Metric {
	case state.AlertMetricSleepSaving:
		v, known = s.SleepGBHours(), s.SleepKnown
	case state.AlertMetricRAMSaving:
		v, known = s.RAMGBHours(), s.RAMKnown
	}
	if !known {
		return 0, false, skipDegraded
	}
	v = math.Round(v*10) / 10
	return v, compareFloat(v, rule.Comparison, rule.Threshold), ""
}

// idleSaving returns app's estimate, read again once it is older than
// api.IdleSavingAlertRefreshMinutes or the app was resized. Rules on the
// same app share one read.
func (e *Evaluator) idleSaving(ctx context.Context, app state.App) apphealth.Savings {
	now := e.now()
	ttl := time.Duration(api.IdleSavingAlertRefreshMinutes) * time.Minute
	e.idleSavingsMu.Lock()
	c, ok := e.idleSavings[app.ID]
	e.idleSavingsMu.Unlock()
	if ok && c.ramMB == app.RAMMB && now.Sub(c.at) < ttl {
		return c.savings
	}
	s := apphealth.ReadSavings(ctx, e.store, app, now)
	e.idleSavingsMu.Lock()
	defer e.idleSavingsMu.Unlock()
	if e.idleSavings == nil {
		e.idleSavings = map[string]idleSavingEntry{}
	}
	for id, old := range e.idleSavings {
		if now.Sub(old.at) >= ttl {
			delete(e.idleSavings, id)
		}
	}
	e.idleSavings[app.ID] = idleSavingEntry{at: now, ramMB: app.RAMMB, savings: s}
	return s
}
