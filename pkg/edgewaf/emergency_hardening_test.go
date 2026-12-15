package edgewaf

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// lightFlood sends, each 10 ms tick, one check from each of n networks
// whose turn it is: about 1.9 checks a second each, 19 a window, under the
// counting minimum (amendment 6). Under 1,000 networks, so an app tracks
// them all (EdgeWAFEmergencyActiveNetworksPerApp over two windows) and none
// is counted as saturation. key names network k.
type lightFlood struct {
	n   int
	key func(k int) emergencyKeys
	est float64
}

func (f lightFlood) tick(i *Inspector, app string, tick int, got map[string]int) {
	for k := range f.n {
		if (tick+k)%53 != 0 {
			continue
		}
		adm := i.admitEmergencyKeys(app, f.key(k), f.est)
		if got != nil {
			got[adm.reason]++
		}
	}
}

// adr: 20261202210153 amendment 8 — a flood spread over 950 /48s of one
// IPv6 /32, each too light to be counted, is held to a few networks' share
// once the app is under pressure, to four networks' worth: the app's budget
// never runs out, the spare budget is not touched, and another client stays
// checked.
func TestAdmitEmergencyIPv6Aggregate(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	flood := lightFlood{n: 950, est: 2.5 * estimateEmergency(), key: func(k int) emergencyKeys {
		ip := fmt.Sprintf("2001:470:%x::1", k)
		return emergencyKeys{network: emergencyNetworkKey(app, ip), aggregate: emergencyAggregateKey(app, ip)}
	}}
	user := emergencyKeys{network: emergencyNetworkKey(app, "192.0.2.1")}
	floodGot, userGot := map[string]int{}, map[string]int{}
	minBalance := float64(api.EdgeWAFEmergencyMsPerAppBurst)
	for tick := 0; tick < 3000; tick++ { // 30 s; about 450 ms/s of flood
		clock.advance(10 * time.Millisecond)
		late := tick >= 1500
		var fg map[string]int
		if late {
			fg = floodGot
		}
		flood.tick(i, app, tick, fg)
		if tick%10 == 0 {
			if r := i.admitEmergencyKeys(app, user, estimateEmergency()).reason; late {
				userGot[r]++
			}
		}
		if late {
			minBalance = min(minBalance, i.emergencyBudgets.balance(app, clock.now()))
		}
	}
	if floodGot[gateway.WAFInlineSkipNetworkBudget] == 0 {
		t.Errorf("the /32 was never held to its share: %v", floodGot)
	}
	if n := userGot[gateway.WAFInlineSkipBudget] + userGot[gateway.WAFInlineSkipNetworkBudget]; n > 0 {
		t.Errorf("the other client was skipped %d times: %v", n, userGot)
	}
	if minBalance <= 0 {
		t.Errorf("the app's budget ran out (min balance %.1f ms): the /32 cap did not hold the flood", minBalance)
	}
	i.emergencySpare.refill(clock.now())
	if b := i.emergencySpare.balance; b < api.EdgeWAFEmergencySpareMsBurst {
		t.Errorf("spare budget used (%.1f of %d ms left): the /32 cap did not hold the flood", b, api.EdgeWAFEmergencySpareMsBurst)
	}
}

// adr: 20261202210153 amendment 8 — the /32 cap applies only under
// pressure: many IPv6 clients of one /32 on an app well inside its budget
// keep a network's share each.
func TestAdmitEmergencyIPv6AggregateOnlyUnderPressure(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	for tick := 0; tick < 1000; tick++ { // 10 s, 20 /48s at 40 checks/s: 80 ms/s
		clock.advance(10 * time.Millisecond)
		for k := range 20 {
			if tick%25 != k%25 {
				continue
			}
			ip := fmt.Sprintf("2a00:1450:%x::1", k)
			keys := emergencyKeys{network: emergencyNetworkKey(app, ip), aggregate: emergencyAggregateKey(app, ip)}
			for range 10 {
				if r := i.admitEmergencyKeys(app, keys, estimateEmergency()).reason; r != "" {
					t.Fatalf("tick %d /48 %d = %q with the app under no pressure", tick, k, r)
				}
			}
		}
	}
}

// adr: 20261202210153 amendment 8 — a flood from 950 IPv4 networks each
// too light to be counted spends more than the app's budget. The node's
// spare budget checks what the app's own refuses, so neither the flood
// nor a light real client passes unchecked; the spare is bounded, so
// floods on several apps at once still skip once it is spent.
func TestAdmitEmergencySparePool(t *testing.T) {
	floodKeys := func(app string) func(int) emergencyKeys {
		return func(k int) emergencyKeys {
			return emergencyKeys{network: emergencyNetworkKey(app, fmt.Sprintf("10.%d.%d.1", k/256, k%256))}
		}
	}
	run := func(apps []string) (floodGot, userGot map[string]int) {
		i, clock := newClockedInspector(&recordingObserver{})
		floodGot, userGot = map[string]int{}, map[string]int{}
		for tick := 0; tick < 2000; tick++ { // 20 s, about 450 ms/s per app
			clock.advance(10 * time.Millisecond)
			late := tick >= 1000
			var fg map[string]int
			if late {
				fg = floodGot
			}
			for _, app := range apps {
				lightFlood{n: 950, est: 2.5 * estimateEmergency(), key: floodKeys(app)}.tick(i, app, tick, fg)
			}
			if tick%100 == 0 { // one check a second: a light real client
				if r := i.admitEmergency(apps[0], emergencyNetworkKey(apps[0], "192.0.2.1"), estimateEmergency()); late {
					userGot[r]++
				}
			}
		}
		return floodGot, userGot
	}

	floodGot, userGot := run([]string{"app-1"})
	if n := floodGot[gateway.WAFInlineSkipBudget] + userGot[gateway.WAFInlineSkipBudget]; n > 0 {
		t.Errorf("one flooded app: %d checks skipped for budget with the spare budget to spare (flood %v, user %v)", n, floodGot, userGot)
	}
	if n := userGot[gateway.WAFInlineSkipNetworkBudget] + floodGot[gateway.WAFInlineSkipNetworkBudget]; n > 0 {
		t.Errorf("light networks refused %d times (flood %v, user %v): the flood is not sub-threshold", n, floodGot, userGot)
	}

	// Three apps at 450 ms/s need 600 ms/s past their own 750: more than
	// the spare's 500, so some checks skip.
	floodGot, _ = run([]string{"app-1", "app-2", "app-3"})
	if floodGot[gateway.WAFInlineSkipBudget] == 0 {
		t.Errorf("three flooded apps never ran out: the spare budget is unbounded (%v)", floodGot)
	}
}

// adr: 20261202210153 amendment 8 — the aggregate key is the client's IPv6
// /32 on the app; IPv4, IPv4-mapped and unknown addresses have none.
func TestEmergencyAggregateKey(t *testing.T) {
	for _, tc := range []struct{ ip, want string }{
		{"2001:470:1:2::1", "a|2001:470::/32"},
		{"2001:470:ffff::1", "a|2001:470::/32"},
		{"203.0.113.7", ""},
		{"::ffff:203.0.113.9", ""},
		{"", ""},
	} {
		if got := emergencyAggregateKey("a", tc.ip); got != tc.want {
			t.Errorf("%q = %q, want %q", tc.ip, got, tc.want)
		}
	}
}

// adr: 20261202210153 amendment 8 — a check the spare budget admitted is
// settled against the spare, not the app; a refused one gives its network
// charges back.
func TestSettleEmergencySpare(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	for i.emergencyBudgets.admit(app, clock.now(), estimateEmergency()) {
	}
	appBefore := i.emergencyBudgets.balance(app, clock.now())
	adm := i.admitEmergencyKeys(app, emergencyKeys{}, estimateEmergency())
	if adm.reason != "" || !adm.spare {
		t.Fatalf("app budget spent = %+v, want admitted on the spare", adm)
	}
	spareBefore := i.emergencySpare.balance
	i.settleEmergency(app, adm, estimateEmergency(), 5*time.Millisecond)
	if got := i.emergencySpare.balance; got > spareBefore-4.8 {
		t.Errorf("spare balance %.2f after a 5 ms check, want about %.2f", got, spareBefore-4.9)
	}
	if got := i.emergencyBudgets.balance(app, clock.now()); got != appBefore {
		t.Errorf("app balance %.2f, want unchanged %.2f", got, appBefore)
	}
}

// adr: 20261202210153 amendment 8 — an IPv4 flood puts the app under
// pressure; a /32 of real IPv6 users, 300 /48s each sending a check a
// second, is never refused for it, and the /32 does not join the fair
// share's network count.
func TestAdmitEmergencyIPv6AggregateSparesRealUsers(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	const app = "app-1"
	userGot := map[string]int{}
	for tick := 0; tick < 2000; tick++ { // 20 s
		clock.advance(10 * time.Millisecond)
		for k := range 8 { // 320 ms/s from eight counted IPv4 networks
			for range 4 {
				_ = i.admitEmergency(app, emergencyNetworkKey(app, fmt.Sprintf("198.51.%d.1", k)), estimateEmergency())
			}
		}
		for k := range 300 {
			if (tick+k)%100 != 0 {
				continue
			}
			ip := fmt.Sprintf("2607:fb90:%x::1", k)
			r := i.admitEmergencyKeys(app, emergencyKeys{network: emergencyNetworkKey(app, ip), aggregate: emergencyAggregateKey(app, ip)}, estimateEmergency()).reason
			if tick >= 1000 {
				userGot[r]++
			}
		}
	}
	if !emergencyUnderPressure(i.emergencyBudgets.balance(app, clock.now())) {
		t.Fatal("the IPv4 flood did not put the app under pressure")
	}
	if n := userGot[gateway.WAFInlineSkipNetworkBudget]; n > 0 {
		t.Errorf("real IPv6 users refused %d times for another flood: %v", n, userGot)
	}
	an := i.emergencyActive.apps[app]
	for key := range an.cur {
		if key == emergencyAggregateKey(app, "2607:fb90::1") {
			t.Errorf("the /32 %s is in the fair share's network table", key)
		}
	}
}
