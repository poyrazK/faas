package edgewaf

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// activeNetworks counts, per app, the client networks that asked for an
// emergency check recently: those seen in the current window or the one
// before it, so the count covers one to two windows of history. Each call
// is O(1); entries are capped in all at maxEntries, past which the whole
// set is forgotten (as budgets does), which only makes shares larger for a
// window.
type activeNetworks struct {
	window     time.Duration
	maxEntries int
	entries    int
	apps       map[string]*appNetworks
}

type appNetworks struct {
	start     time.Time
	cur, prev map[string]struct{}
	// fresh counts cur's networks that are not in prev, so the union is
	// len(prev) + fresh.
	fresh int
}

func newActiveNetworks(window time.Duration, maxEntries int) *activeNetworks {
	return &activeNetworks{window: window, maxEntries: maxEntries, apps: map[string]*appNetworks{}}
}

// seen records network asking for a check of appID at now and returns how
// many networks are active for the app.
func (a *activeNetworks) seen(appID, network string, now time.Time) int {
	an := a.apps[appID]
	if an == nil {
		if len(a.apps) >= maxTrackedApps {
			a.reset()
		}
		an = &appNetworks{start: now, cur: map[string]struct{}{}}
		a.apps[appID] = an
	}
	if elapsed := now.Sub(an.start); elapsed >= a.window {
		a.entries -= len(an.prev)
		an.prev = an.cur
		if elapsed >= 2*a.window {
			a.entries -= len(an.prev)
			an.prev = nil
		}
		an.cur, an.fresh, an.start = map[string]struct{}{}, 0, now
	}
	if _, ok := an.cur[network]; !ok {
		if a.entries >= a.maxEntries {
			a.reset()
			return a.seen(appID, network, now)
		}
		an.cur[network] = struct{}{}
		a.entries++
		if _, ok := an.prev[network]; !ok {
			an.fresh++
		}
	}
	return len(an.prev) + an.fresh
}

func (a *activeNetworks) reset() {
	a.apps, a.entries = map[string]*appNetworks{}, 0
}

// fairNetworkRate is one network's share of an app's emergency budget while
// the app is under pressure: the app's rate split over its active networks,
// never more than the usual network share, with a burst of two seconds of it.
func fairNetworkRate(active int) budgetRate {
	per := min(emergencyNetworkRate.perSecond, emergencyRate.perSecond/float64(max(active, 1)))
	return budgetRate{perSecond: per, burst: min(emergencyNetworkRate.burst, 2*per)}
}

// emergencyUnderPressure reports whether an app's emergency budget balance
// is below the fair-share threshold.
func emergencyUnderPressure(balance float64) bool {
	return balance < emergencyRate.burst*api.EdgeWAFEmergencyFairSharePressurePercent/100
}
