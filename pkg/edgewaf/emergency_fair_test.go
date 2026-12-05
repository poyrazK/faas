package edgewaf

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// adr: 20261202210153 amendment 6 — a flood spread over many networks, each
// under the usual fifth, would spend the app's whole emergency budget and
// pass its own and every other client's requests unchecked. Under pressure
// each network's share shrinks to the app's rate over its active networks:
// the heavy networks are refused, the light ones keep being checked.
func TestAdmitEmergencyFairShare(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const (
		app   = "app-1"
		heavy = 10 // networks each sending 40 ms/s of checks, under the usual 50
		light = 40 // networks each sending 1 ms/s
		step  = 10 * time.Millisecond
	)
	heavyNet := func(k int) string { return emergencyNetworkKey(app, fmt.Sprintf("198.51.%d.1", k)) }
	lightNet := func(k int) string { return emergencyNetworkKey(app, fmt.Sprintf("203.0.%d.1", k)) }
	type tally map[string]int
	heavyGot, lightGot := tally{}, tally{}
	for tick := 0; tick < 1000; tick++ { // 10 s
		clock.advance(step)
		late := tick >= 500 // judge the last 5 s, after the flood's first burst
		for k := range heavy {
			for range 4 { // 400 checks/s of 0.1 ms
				if r := i.admitEmergency(app, heavyNet(k), estimateEmergency()); late {
					heavyGot[r]++
				}
			}
		}
		if tick%10 == 0 { // 10 checks/s
			for k := range light {
				if r := i.admitEmergency(app, lightNet(k), estimateEmergency()); late {
					lightGot[r]++
				}
			}
		}
	}
	if n := lightGot[gateway.WAFInlineSkipBudget] + lightGot[gateway.WAFInlineSkipNetworkBudget]; n > 0 {
		t.Errorf("light networks skipped %d of %d checks (%v), want all checked", n, n+lightGot[""], lightGot)
	}
	if heavyGot[gateway.WAFInlineSkipNetworkBudget] == 0 {
		t.Errorf("heavy networks were never held to their fair share: %v", heavyGot)
	}
	if n := heavyGot[gateway.WAFInlineSkipBudget]; n > heavyGot[""]/10 {
		t.Errorf("the app's budget ran out %d times (%v): the fair share did not hold the flood under it", n, heavyGot)
	}
	// The flood's checks still get the app's rate minus the light networks'.
	admittedMs := float64(heavyGot[""]+lightGot[""]) * estimateEmergency() / 5
	if admittedMs < 0.8*api.EdgeWAFEmergencyMsPerAppPerSecond {
		t.Errorf("checked %.0f ms/s, want close to the app's %d ms/s", admittedMs, api.EdgeWAFEmergencyMsPerAppPerSecond)
	}
}

// adr: 20261202210153 amendment 6 — the fair share applies only under
// pressure: an app with many quiet networks and one busy one, well inside
// its budget, keeps the usual fifth for each network.
func TestAdmitEmergencyFairShareOnlyUnderPressure(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	for k := range 200 {
		if r := i.admitEmergency(app, emergencyNetworkKey(app, fmt.Sprintf("10.0.%d.1", k)), estimateEmergency()); r != "" {
			t.Fatalf("quiet network %d = %q", k, r)
		}
	}
	busy := emergencyNetworkKey(app, "192.0.2.1")
	refused := 0
	for tick := 0; tick < 300; tick++ { // 3 s at 30 ms/s, under the usual 50
		clock.advance(10 * time.Millisecond)
		for range 3 {
			if r := i.admitEmergency(app, busy, estimateEmergency()); r != "" {
				refused++
			}
		}
	}
	if refused > 0 {
		t.Errorf("busy network refused %d times with the app under no pressure (200 active networks)", refused)
	}
}

// adr: 20261202210153 amendment 6 — fairNetworkRate splits the app's rate,
// capped at the usual network share, with a two-second burst.
func TestFairNetworkRate(t *testing.T) {
	for _, tc := range []struct {
		active      int
		perSecond   float64
		burst       float64
		description string
	}{
		{0, api.EdgeWAFEmergencyMsPerNetworkPerSecond, api.EdgeWAFEmergencyMsPerNetworkBurst, "no networks yet"},
		{1, api.EdgeWAFEmergencyMsPerNetworkPerSecond, api.EdgeWAFEmergencyMsPerNetworkBurst, "capped at the usual share"},
		{5, api.EdgeWAFEmergencyMsPerNetworkPerSecond, api.EdgeWAFEmergencyMsPerNetworkBurst, "five networks: a fifth each"},
		{50, 5, 10, "fifty networks"},
		{1000, 0.25, 0.5, "a thousand networks"},
	} {
		got := fairNetworkRate(tc.active)
		if got.perSecond != tc.perSecond || got.burst != tc.burst {
			t.Errorf("%s: fairNetworkRate(%d) = %+v, want %v/s burst %v", tc.description, tc.active, got, tc.perSecond, tc.burst)
		}
	}
}

// adr: 20261202210153 amendment 6 — a network stays active for one to two
// windows after its last check, per app, and the count is bounded.
func TestActiveNetworks(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	a := newActiveNetworks(10*time.Second, 5)
	at := func(d time.Duration) time.Time { return start.Add(d) }
	for _, step := range []struct {
		app, network string
		at           time.Duration
		want         int
	}{
		{"a", "n1", 0, 1},
		{"a", "n1", time.Second, 1},
		{"a", "n2", 2 * time.Second, 2},
		{"b", "n1", 2 * time.Second, 1},  // apps are counted apart
		{"a", "n3", 11 * time.Second, 3}, // n1, n2 from the previous window
		{"a", "n1", 12 * time.Second, 3}, // n1 again: not counted twice
		{"a", "n3", 22 * time.Second, 2}, // n2 has aged out: n1, n3 remain
		{"a", "n4", 45 * time.Second, 1}, // two windows idle: all aged out
	} {
		if got := a.seen(step.app, step.network, at(step.at)); got != step.want {
			t.Fatalf("seen(%s, %s) at %v = %d, want %d", step.app, step.network, step.at, got, step.want)
		}
	}
	// Past maxEntries the set is forgotten rather than grown.
	for k := range 10 {
		a.seen("c", fmt.Sprintf("x%d", k), at(46*time.Second))
	}
	if a.entries > 5 {
		t.Errorf("entries = %d, want at most 5", a.entries)
	}
}
