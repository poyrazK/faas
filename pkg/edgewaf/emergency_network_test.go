package edgewaf

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// adr: 20261202210153 amendment 4 — each client network (/24, IPv6 /48)
// has its own share of the app's emergency budget. A network over its share
// is refused while a block rule the app has not excluded applies, and
// passes unchecked otherwise; the app's other networks keep being checked.
func TestCheckEmergencyNetworkShare(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    string
		exclude []string
		refuse  bool
	}{
		{"block", api.EdgeWAFEmergencyModeBlock, nil, true},
		{"observe only", api.EdgeWAFEmergencyModeObserve, nil, false},
		{"block rule excluded", api.EdgeWAFEmergencyModeBlock, []string{"GM-0001"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := NewEmergencyRules(nil)
			set := []api.EdgeWAFEmergencyRule{emergencyRule("GM-0001", tc.mode, jndiRule)}
			if tc.exclude != nil {
				// The app must still have an active rule to be checked at all.
				set = append(set, emergencyRule("GM-0002", api.EdgeWAFEmergencyModeObserve,
					`SecRule REQUEST_URI "@contains /never" "id:10002,phase:1"`))
			}
			if err := rules.Set(emergencyJSON(t, set...)); err != nil {
				t.Fatal(err)
			}
			i, _ := newClockedInspector(&recordingObserver{})
			i.WithEmergencyRules(rules)
			flood := emergencySample(nil, "/", "")
			flood.ClientIP = "198.51.100.10"
			network := emergencyNetworkKey(flood.AppID, flood.ClientIP)
			for i.admitEmergency(flood.AppID, network, estimateEmergency()) == "" {
			}
			// Another host in the same /24 shares the spent share.
			flood.ClientIP = "198.51.100.200"
			res := i.CheckEmergency(flood, tc.exclude)
			if res.Outcome != gateway.WAFInlineSkipped || res.SkipReason != gateway.WAFInlineSkipNetworkBudget || res.Refuse != tc.refuse {
				t.Fatalf("flooding network = %+v, want skipped (network_budget), refuse=%v", res, tc.refuse)
			}
			other := emergencySample(map[string]string{"User-Agent": "${jndi:ldap://x/a}"}, "/", "")
			other.ClientIP = "198.51.101.10"
			if res := i.CheckEmergency(other, tc.exclude); res.Outcome == gateway.WAFInlineSkipped {
				t.Fatalf("other network = %+v, want checked", res)
			}
		})
	}
}

// adr: 20261202210153 amendment 4 — a network's share is a fifth of the
// app's budget and refills; a check the app's budget refuses costs the
// network nothing; an unknown client address is charged to the app alone.
func TestAdmitEmergencyNetworkShare(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	network := emergencyNetworkKey("app-1", "203.0.113.7")
	n := 0
	for i.admitEmergency("app-1", network, estimateEmergency()) == "" {
		n++
	}
	if want := int(api.EdgeWAFEmergencyMsPerNetworkBurst / estimateEmergency()); n < want-1 || n > want+1 {
		t.Errorf("one network admitted %d checks from a full burst, want about %d", n, want)
	}
	clock.advance(time.Second)
	if r := i.admitEmergency("app-1", network, estimateEmergency()); r != "" {
		t.Errorf("after a second = %q, want admitted", r)
	}

	// Spend the app's budget from many networks: the next network is
	// refused for the app's budget and keeps its own share.
	for k := 0; ; k++ {
		if r := i.admitEmergency("app-1", emergencyNetworkKey("app-1", fmt.Sprintf("10.%d.%d.1", k/256, k%256)), estimateEmergency()); r == gateway.WAFInlineSkipBudget {
			break
		}
	}
	fresh := emergencyNetworkKey("app-1", "192.0.2.1")
	if r := i.admitEmergency("app-1", fresh, estimateEmergency()); r != gateway.WAFInlineSkipBudget {
		t.Fatalf("app budget spent = %q, want budget", r)
	}
	// Under pressure its share is the fair one (amendment 6), still whole.
	if b := i.emergencyNetworkBudgets.m[fresh]; b == nil || b.balance != b.rate.burst {
		t.Errorf("network charged for a check the app refused: %+v", b)
	}
	if r := i.admitEmergency("app-1", "", estimateEmergency()); r != gateway.WAFInlineSkipBudget {
		t.Errorf("unknown address = %q, want budget", r)
	}
}

// adr: 20261202210153 amendment 4 — networks are /24 and IPv6 /48 per app;
// IPv4-mapped IPv6 is IPv4.
func TestEmergencyNetworkKey(t *testing.T) {
	for _, tc := range []struct{ ip, want string }{
		{"203.0.113.7", "a|203.0.113.0/24"},
		{"::ffff:203.0.113.9", "a|203.0.113.0/24"},
		{"2001:db8:1:2::1", "a|2001:db8:1::/48"},
		{"", ""},
		{"not-an-ip", ""},
	} {
		if got := emergencyNetworkKey("a", tc.ip); got != tc.want {
			t.Errorf("%q = %q, want %q", tc.ip, got, tc.want)
		}
	}
}
