package edgewaf

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// activeNetworks counts, per app, the client networks that asked for at
// least minChecks emergency checks within the current window or the one
// before it, so the count covers one to two windows of history; windows
// start on whole multiples of the window from the app's first check. Each
// call is O(1) apart from one O(networks) pass per app and window. One app
// tracks at most perApp networks per window (past that its count only
// saturates), and apps idle for two windows are dropped once a window, so a
// flood on one app cannot crowd out the counts of others. Past maxEntries in
// all, or maxApps apps, new networks are not tracked until a sweep frees
// room: counts then stay where they are, which only keeps shares larger.
type activeNetworks struct {
	window     time.Duration
	minChecks  int
	perApp     int
	maxEntries int
	maxApps    int
	entries    int
	lastSweep  time.Time
	apps       map[string]*appNetworks
}

type appNetworks struct {
	start time.Time
	// cur and prev count each network's checks in the current and the
	// previous window.
	cur, prev map[string]int
	// prevActive is how many of prev's networks reached minChecks; fresh
	// is how many of cur's reached it without having done so in prev, so
	// the active count is prevActive + fresh.
	prevActive, fresh int
}

func newActiveNetworks(window time.Duration, minChecks, perApp, maxEntries, maxApps int) *activeNetworks {
	return &activeNetworks{window: window, minChecks: max(minChecks, 1), perApp: perApp,
		maxEntries: maxEntries, maxApps: maxApps, apps: map[string]*appNetworks{}}
}

func newEmergencyActiveNetworks() *activeNetworks {
	return newActiveNetworks(api.EdgeWAFEmergencyActiveNetworkWindow, api.EdgeWAFEmergencyActiveNetworkMinChecks,
		api.EdgeWAFEmergencyActiveNetworksPerApp, maxTrackedNetworks, maxTrackedApps)
}

// seen records network asking for a check of appID at now. It returns how
// many networks are active for the app and whether network is one of them
// (a network below the minimum keeps the usual share).
func (a *activeNetworks) seen(appID, network string, now time.Time) (active int, counted bool) {
	a.sweep(now)
	an := a.apps[appID]
	if an == nil {
		if len(a.apps) >= a.maxApps {
			return 0, false
		}
		an = &appNetworks{start: now, cur: map[string]int{}}
		a.apps[appID] = an
	}
	a.rotate(an, now)
	n, ok := an.cur[network]
	if !ok {
		if len(an.cur) >= a.perApp || a.entries >= a.maxEntries {
			return an.prevActive + an.fresh, an.prev[network] >= a.minChecks
		}
		a.entries++
	}
	n++
	an.cur[network] = n
	if n == a.minChecks && an.prev[network] < a.minChecks {
		an.fresh++
	}
	return an.prevActive + an.fresh, n >= a.minChecks || an.prev[network] >= a.minChecks
}

// rotate moves an's windows forward to the one holding now.
func (a *activeNetworks) rotate(an *appNetworks, now time.Time) {
	elapsed := now.Sub(an.start)
	if elapsed < a.window {
		return
	}
	a.entries -= len(an.prev)
	if elapsed >= 2*a.window {
		a.entries -= len(an.cur)
		an.prev, an.prevActive = nil, 0
	} else {
		an.prev, an.prevActive = an.cur, 0
		for _, n := range an.prev {
			if n >= a.minChecks {
				an.prevActive++
			}
		}
	}
	an.cur, an.fresh = map[string]int{}, 0
	an.start = an.start.Add(elapsed - elapsed%a.window)
}

// sweep drops, once a window, the apps with no check for two windows.
func (a *activeNetworks) sweep(now time.Time) {
	if now.Sub(a.lastSweep) < a.window {
		return
	}
	a.lastSweep = now
	for appID, an := range a.apps {
		if now.Sub(an.start) >= 2*a.window {
			a.entries -= len(an.cur) + len(an.prev)
			delete(a.apps, appID)
		}
	}
}

// fairNetworkRate is one network's share of an app's emergency budget while
// the app is under pressure: the app's rate split over its active networks,
// never more than the usual network share, with a burst of
// EdgeWAFEmergencyFairShareBurstSeconds of it.
func fairNetworkRate(active int) budgetRate {
	per := min(emergencyNetworkRate.perSecond, emergencyRate.perSecond/float64(max(active, 1)))
	return budgetRate{perSecond: per, burst: min(emergencyNetworkRate.burst, api.EdgeWAFEmergencyFairShareBurstSeconds*per)}
}

// emergencyUnderPressure reports whether an app's emergency budget balance
// is below the fair-share threshold.
func emergencyUnderPressure(balance float64) bool {
	return balance < emergencyRate.burst*api.EdgeWAFEmergencyFairSharePressurePercent/100
}
