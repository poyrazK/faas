package edgewaf

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// activeNetworks counts, per app, the client networks that asked for at
// least minChecks emergency checks within the current window or the one
// before it, so the count covers one to two windows of history; windows
// start on whole multiples of the window from the app's first check. Each
// call is O(1) apart from one O(networks) pass per app and window and, when
// the tracking is full, one O(apps) eviction.
//
// One app tracks at most perApp networks over both windows. Past that the
// app is saturated: a network it does not track counts as active, so a
// flood cannot slip fresh networks under the fair share by filling the
// table. Apps idle for two windows are dropped once a window; past
// maxEntries networks or maxApps apps in all, the app holding the most
// entries is forgotten (its count restarts), so floods on a few apps cannot
// stop another app's networks from being counted.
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
	// lightCur and lightPrev count the checks asked for by networks not
	// counted as active, in the current and the previous window.
	lightCur, lightPrev int
}

// lightPerSecond is the rate of checks asked for by an's uncounted
// networks over its one or two windows (at least a second of them).
func (a *activeNetworks) lightPerSecond(an *appNetworks, now time.Time) float64 {
	span := now.Sub(an.start)
	if an.prev != nil {
		span += a.window
	}
	return float64(an.lightCur+an.lightPrev) / max(span.Seconds(), 1)
}

func (an *appNetworks) size() int { return len(an.cur) + len(an.prev) }

func newActiveNetworks(window time.Duration, minChecks, perApp, maxEntries, maxApps int) *activeNetworks {
	return &activeNetworks{window: window, minChecks: max(minChecks, 1), perApp: perApp,
		maxEntries: maxEntries, maxApps: maxApps, apps: map[string]*appNetworks{}}
}

func newEmergencyActiveNetworks() *activeNetworks {
	return newActiveNetworks(api.EdgeWAFEmergencyActiveNetworkWindow, api.EdgeWAFEmergencyActiveNetworkMinChecks,
		api.EdgeWAFEmergencyActiveNetworksPerApp, maxTrackedNetworks, maxTrackedApps)
}

// networkActivity is what seen reports for one check: how many networks
// are active for the app, whether the asking network is one of them (a
// network below the minimum keeps the usual share), and how many checks a
// second the app's uncounted networks ask for.
type networkActivity struct {
	active         int
	counted        bool
	lightPerSecond float64
}

// seen records network asking for a check of appID at now.
func (a *activeNetworks) seen(appID, network string, now time.Time) networkActivity {
	a.sweep(now)
	an := a.apps[appID]
	if an == nil {
		if len(a.apps) >= a.maxApps {
			a.evictLargest(appID)
		}
		an = &appNetworks{start: now, cur: map[string]int{}}
		a.apps[appID] = an
	}
	a.rotate(an, now)
	n, ok := an.cur[network]
	if !ok {
		if an.size() >= a.perApp {
			// Saturated: count the untracked network as one more active.
			return networkActivity{active: an.prevActive + an.fresh + 1, counted: true, lightPerSecond: a.lightPerSecond(an, now)}
		}
		if a.entries >= a.maxEntries {
			a.evictLargest(appID)
		}
		a.entries++
	}
	n++
	an.cur[network] = n
	if n == a.minChecks && an.prev[network] < a.minChecks {
		an.fresh++
	}
	counted := n >= a.minChecks || an.prev[network] >= a.minChecks
	if !counted {
		an.lightCur++
	}
	return networkActivity{active: an.prevActive + an.fresh, counted: counted, lightPerSecond: a.lightPerSecond(an, now)}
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
		an.prev, an.prevActive, an.lightPrev = nil, 0, 0
	} else {
		an.prev, an.prevActive, an.lightPrev = an.cur, 0, an.lightCur
		for _, n := range an.prev {
			if n >= a.minChecks {
				an.prevActive++
			}
		}
	}
	an.cur, an.fresh, an.lightCur = map[string]int{}, 0, 0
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
			a.entries -= an.size()
			delete(a.apps, appID)
		}
	}
}

// evictLargest forgets the app tracking the most networks, other than keep
// unless it is the only one.
func (a *activeNetworks) evictLargest(keep string) {
	victim, most := "", -1
	for appID, an := range a.apps {
		if appID != keep && an.size() > most {
			victim, most = appID, an.size()
		}
	}
	if victim == "" {
		victim = keep
	}
	if an, ok := a.apps[victim]; ok {
		a.entries -= an.size()
		delete(a.apps, victim)
	}
}

// fairNetworkRate is one counted network's share of an app's emergency
// budget while the app is under pressure: the app's rate less the reserve
// and less lightMsPerSecond (what the uncounted networks spend), split over
// its active networks, never more than the usual network share, with a
// burst of EdgeWAFEmergencyFairShareBurstSeconds of it. When the uncounted
// networks alone spend the shared part, the counted ones get nothing until
// the pressure ends.
func fairNetworkRate(active int, lightMsPerSecond float64) budgetRate {
	shared := max(emergencyRate.perSecond*(100-api.EdgeWAFEmergencyFairShareReservePercent)/100-lightMsPerSecond, 0)
	per := min(emergencyNetworkRate.perSecond, shared/float64(max(active, 1)))
	return budgetRate{perSecond: per, burst: min(emergencyNetworkRate.burst, api.EdgeWAFEmergencyFairShareBurstSeconds*per)}
}

// emergencyUnderPressure reports whether an app's emergency budget balance
// is below the fair-share threshold.
func emergencyUnderPressure(balance float64) bool {
	return balance < emergencyRate.burst*api.EdgeWAFEmergencyFairSharePressurePercent/100
}
