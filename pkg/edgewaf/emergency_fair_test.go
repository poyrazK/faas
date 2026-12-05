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
		{5, 45, 90, "five networks: 90% of the rate between them"},
		{50, 4.5, 9, "fifty networks"},
		{1000, 0.225, 0.45, "a thousand networks"},
	} {
		got := fairNetworkRate(tc.active, 0)
		if got.perSecond != tc.perSecond || got.burst != tc.burst {
			t.Errorf("%s: fairNetworkRate(%d) = %+v, want %v/s burst %v", tc.description, tc.active, got, tc.perSecond, tc.burst)
		}
	}
}

// adr: 20261202210153 amendment 6 — a network stays active for one to two
// windows after its last check, per app, on windows aligned to the app's
// first check.
func TestActiveNetworks(t *testing.T) {
	start := time.Unix(1_700_000_000, 0)
	a := newActiveNetworks(10*time.Second, 1, 100, 100, 100)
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
		{"a", "n3", 22 * time.Second, 2}, // window 20-30 s: n2 has aged out
		{"a", "n4", 45 * time.Second, 1}, // two windows idle: all aged out
	} {
		if got := a.seen(step.app, step.network, at(step.at)).active; got != step.want {
			t.Fatalf("seen(%s, %s) at %v = %d, want %d", step.app, step.network, step.at, got, step.want)
		}
	}
	// A network seen at 0 s is gone by 20 s even when the app's next check
	// comes just before then: windows do not drift to the check times.
	w := newActiveNetworks(10*time.Second, 1, 100, 100, 100)
	w.seen("a", "n1", at(0))
	w.seen("a", "n2", at(19900*time.Millisecond))
	if got := w.seen("a", "n2", at(20100*time.Millisecond)).active; got != 1 {
		t.Errorf("at 20.1 s = %d active, want 1 (n1 aged out)", got)
	}
}

// adr: 20261202210153 amendment 6 — a network counts only once it has asked
// for the minimum number of checks in a window, so one request each from
// many networks does not shrink anyone's share.
func TestActiveNetworksMinChecks(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := newActiveNetworks(10*time.Second, 3, 100, 100, 100)
	for k, want := range []struct {
		active  int
		counted bool
	}{{0, false}, {0, false}, {1, true}, {1, true}} {
		if act := a.seen("a", "n1", now); act.active != want.active || act.counted != want.counted {
			t.Fatalf("check %d: active %d counted %v, want %d %v", k+1, act.active, act.counted, want.active, want.counted)
		}
	}
	for k := range 50 {
		a.seen("a", fmt.Sprintf("sprinkle-%d", k), now)
	}
	if active := a.seen("a", "n1", now).active; active != 1 {
		t.Errorf("after 50 one-check networks active = %d, want 1", active)
	}
	// Counted in the previous window, n1 stays counted from its first check
	// in the next.
	if act := a.seen("a", "n1", now.Add(11*time.Second)); act.active != 1 || !act.counted {
		t.Errorf("next window: active %d counted %v, want 1 true", act.active, act.counted)
	}
}

// adr: 20261202210153 amendment 6 — one app rotating through fresh networks
// fills only its own share of the tracking, and apps idle for two windows
// are dropped, so other apps keep their counts.
func TestActiveNetworksBounds(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := newActiveNetworks(10*time.Second, 1, 5, 12, 3)
	for k := range 1000 {
		a.seen("flooded", fmt.Sprintf("x%d", k), now)
	}
	for k := range 4 {
		a.seen("other", fmt.Sprintf("y%d", k), now)
	}
	if got := a.seen("other", "y0", now).active; got != 4 {
		t.Errorf("other app = %d active, want 4 despite the flood on another app", got)
	}
	if got := a.seen("flooded", "x0", now).active; got != 5 {
		t.Errorf("flooded app = %d active, want its cap 5", got)
	}
	// Saturated, the flooded app counts a fresh network as active anyway, so
	// fresh networks cannot slip under its fair share.
	if act := a.seen("flooded", "x-fresh", now); act.active != 6 || !act.counted {
		t.Errorf("fresh network on a saturated app = %d active counted %v, want 6 true", act.active, act.counted)
	}
	a.seen("third", "z0", now)
	// Past maxApps the largest app (the flooded one) is forgotten, not the
	// new one.
	if got := a.seen("fourth", "w0", now).active; got != 1 {
		t.Errorf("past maxApps a new app = %d active, want 1", got)
	}
	if _, ok := a.apps["flooded"]; ok {
		t.Errorf("the largest app was kept past maxApps")
	}
	if got := a.seen("other", "y1", now).active; got != 4 {
		t.Errorf("other app = %d active after the eviction, want 4", got)
	}
	// Two windows later the idle apps are swept and their entries freed.
	later := now.Add(25 * time.Second)
	if got := a.seen("fourth", "w0", later).active; got != 1 {
		t.Errorf("after the sweep a new app = %d active, want 1", got)
	}
	if a.entries != 1 || len(a.apps) != 1 {
		t.Errorf("after the sweep entries %d apps %d, want 1 and 1", a.entries, len(a.apps))
	}
}

// adr: 20261202210153 amendment 6 — thousands of networks sending one
// request each while an app is under pressure do not shrink a real user's
// share: the user, below the minimum, keeps the usual fifth and is never
// refused for it.
func TestAdmitEmergencyFairShareIgnoresSprinkle(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	user := emergencyNetworkKey(app, "192.0.2.1")
	userGot := map[string]int{}
	sprinkle := 0
	for tick := 0; tick < 1000; tick++ { // 10 s
		clock.advance(10 * time.Millisecond)
		for k := range 6 { // 270 ms/s from six heavy networks: pressure
			for range 4 {
				_ = i.admitEmergency(app, emergencyNetworkKey(app, fmt.Sprintf("198.51.%d.1", k)), estimateEmergency()*45/40)
			}
		}
		for range 5 { // 5,000 networks, one request each
			_ = i.admitEmergency(app, emergencyNetworkKey(app, fmt.Sprintf("10.%d.%d.1", sprinkle/256, sprinkle%256)), estimateEmergency())
			sprinkle++
		}
		if tick%7 == 0 { // the user: about 14 requests a window, under the minimum
			userGot[i.admitEmergency(app, user, estimateEmergency())]++
		}
	}
	if n := userGot[gateway.WAFInlineSkipNetworkBudget]; n > 0 {
		t.Errorf("the user was refused %d times by a share shrunk by one-request networks: %v", n, userGot)
	}
	// The reserve left by the counted networks' shares covers the sprinkle,
	// so the app's budget never runs out and the user is always checked.
	if n := userGot[gateway.WAFInlineSkipBudget]; n > 0 {
		t.Errorf("the app's budget ran out: the user's checks were skipped %d times: %v", n, userGot)
	}
}

// adr: 20261202210153 amendment 6 — heavy networks mixed with many networks
// each just under the counting minimum: the counted networks share only
// what the uncounted ones leave, so the app's budget does not run out and
// the uncounted networks keep being checked.
func TestAdmitEmergencyFairShareSubtractsLight(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	lightGot := map[string]int{}
	for tick := 0; tick < 2000; tick++ { // 20 s
		clock.advance(10 * time.Millisecond)
		late := tick >= 1000
		for k := range 6 { // 270 ms/s from six heavy networks
			for range 4 {
				_ = i.admitEmergency(app, emergencyNetworkKey(app, fmt.Sprintf("198.51.%d.1", k)), estimateEmergency()*45/40)
			}
		}
		for k := range 400 { // 400 networks at 1.5 checks/s: 60 ms/s, 15 a window
			if (tick+k)%67 != 0 {
				continue
			}
			if r := i.admitEmergency(app, emergencyNetworkKey(app, fmt.Sprintf("10.%d.%d.1", k/256, k%256)), estimateEmergency()); late {
				lightGot[r]++
			}
		}
	}
	if n := lightGot[gateway.WAFInlineSkipBudget] + lightGot[gateway.WAFInlineSkipNetworkBudget]; n > 0 {
		t.Errorf("uncounted networks skipped %d of %d checks: %v", n, n+lightGot[""], lightGot)
	}
}
