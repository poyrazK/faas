package egressblocked_test

import (
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/egressblocked"
)

func TestExplain(t *testing.T) {
	base := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 3}
	allowlisted := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 3,
		Allowlist: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}}
	withPort := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 3, Ports: []int{8443}}
	full := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 1, Ports: []int{5432}, UpgradeRaisesPorts: true}
	topPlanFull := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 1, Ports: []int{5432}}
	free := egressblocked.Settings{Slug: "shop", UpgradeRaisesPorts: true}
	cases := []struct {
		name    string
		s       egressblocked.Settings
		ip      string
		proto   string
		port    int
		reason  string
		command string
	}{
		{"metadata", base, "169.254.169.254", "tcp", 80, api.EgressBlockedReasonMetadata, ""},
		{"rfc1918", base, "172.16.0.5", "tcp", 22, api.EgressBlockedReasonInternal, ""},
		{"ipv6 ula", base, "fd12::1", "tcp", 443, api.EgressBlockedReasonInternal, ""},
		{"udp", base, "192.0.2.10", "udp", 161, api.EgressBlockedReasonNonTCP, ""},
		{"smtp 25 even allowlisted", allowlisted, "203.0.113.9", "tcp", 25, api.EgressBlockedReasonMailPort, "gregale app shop egress-allowlist add <provider-cidr>"},
		{"submission not allowlisted", base, "198.51.100.25", "tcp", 587, api.EgressBlockedReasonMailPort, "gregale app shop egress-allowlist add 198.51.100.25/32"},
		{"ssh forbidden even allowlisted", allowlisted, "203.0.113.9", "tcp", 22, api.EgressBlockedReasonForbiddenPort, ""},
		{"port not open", base, "192.0.2.10", "tcp", 8443, api.EgressBlockedReasonPortNotOpen, "gregale app shop egress-ports add 8443"},
		{"port not open, plan full", full, "192.0.2.10", "tcp", 8443, api.EgressBlockedReasonPortNotOpen, ""},
		{"port not open, top plan full", topPlanFull, "192.0.2.10", "tcp", 8443, api.EgressBlockedReasonPortNotOpen, ""},
		{"port not open, no extra ports on plan", free, "192.0.2.10", "tcp", 8443, api.EgressBlockedReasonPortNotOpen, ""},
		{"outside allowlist on a closed port", allowlisted, "192.0.2.10", "tcp", 8443, api.EgressBlockedReasonOutsideAllowlist, "gregale app shop egress-allowlist add 192.0.2.10/32"},
		{"outside allowlist", allowlisted, "192.0.2.10", "tcp", 443, api.EgressBlockedReasonOutsideAllowlist, "gregale app shop egress-allowlist add 192.0.2.10/32"},
		{"unresolved", withPort, "192.0.2.10", "tcp", 8443, api.EgressBlockedReasonUnresolved, "gregale app shop egress-allowlist add 192.0.2.10/32"},
		{"allowed now", allowlisted, "203.0.113.9", "tcp", 8443, api.EgressBlockedReasonOther, ""},
		{"submission allowlisted is allowed now", allowlisted, "203.0.113.9", "tcp", 465, api.EgressBlockedReasonOther, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var d api.AppBlockedEgressDestination
			egressblocked.Explain(tc.s, netip.MustParseAddr(tc.ip), tc.proto, tc.port, &d)
			if d.Reason != tc.reason {
				t.Fatalf("reason = %q, want %q", d.Reason, tc.reason)
			}
			if d.FixCommand != tc.command {
				t.Fatalf("fix command = %q, want %q", d.FixCommand, tc.command)
			}
			if d.Detail == "" || d.Fix == "" {
				t.Fatalf("detail and fix must be set: %+v", d)
			}
			if d.Reason == api.EgressBlockedReasonPortNotOpen {
				// The resolver check runs before the port policy.
				if !strings.Contains(d.Fix, "connect by hostname") {
					t.Fatalf("port fix must name the resolver check: %q", d.Fix)
				}
				if strings.Contains(strings.ToLower(d.Fix), "upgrade") != tc.s.UpgradeRaisesPorts && len(tc.s.Ports) >= tc.s.ExtraPortsMax {
					t.Fatalf("upgrade advice = %q with UpgradeRaisesPorts=%t", d.Fix, tc.s.UpgradeRaisesPorts)
				}
			}
		})
	}
}

func TestBuildKeepsOrderAndTotal(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	groups := []egressblocked.Group{
		{IP: netip.MustParseAddr("198.51.100.25"), Port: 25, Protocol: "tcp", Attempts: 2, FirstSeen: now.Add(-3 * time.Hour), LastSeen: now.Add(-time.Minute)},
		{IP: netip.MustParseAddr("172.16.0.5"), Port: 22, Attempts: 1, FirstSeen: now.Add(-2 * time.Hour), LastSeen: now.Add(-2 * time.Hour)},
	}
	out := egressblocked.Build(egressblocked.Input{Settings: egressblocked.Settings{Slug: "shop"}, Groups: groups,
		Since: now.Add(-24 * time.Hour), Until: now, Total: 2})
	if out.App != "shop" || out.Truncated || out.Total != 2 || len(out.Destinations) != 2 {
		t.Fatalf("response = %+v", out)
	}
	if d := out.Destinations[0]; d.RemotePort != 25 || d.Attempts != 2 || d.Reason != api.EgressBlockedReasonMailPort {
		t.Fatalf("first = %+v", d)
	}
	if d := out.Destinations[1]; d.Protocol != "tcp" || d.Reason != api.EgressBlockedReasonInternal {
		t.Fatalf("second = %+v", d)
	}
	more := egressblocked.Build(egressblocked.Input{Settings: egressblocked.Settings{Slug: "shop"}, Groups: groups[:1], Total: 2})
	if !more.Truncated || more.Total != 2 {
		t.Fatalf("a total above the groups returned must mark the report truncated: %+v", more)
	}
}

func TestParseQuery(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		query     string
		window    time.Duration
		limit     int
		bad       bool
		overLimit bool
	}{
		{"", 24 * time.Hour, api.AppBlockedEgressDestinationsDefault, false, false},
		{"since=90m&limit=10", 90 * time.Minute, 10, false, false},
		{"since=7d", 7 * 24 * time.Hour, api.AppBlockedEgressDestinationsDefault, false, false},
		{"since=8d", 0, 0, true, true},
		{"since=-1h", 0, 0, true, false},
		{"since=soon", 0, 0, true, false},
		{"limit=0", 0, 0, true, false},
		{"limit=201", 0, 0, true, true},
	}
	for _, tc := range cases {
		q, _ := url.ParseQuery(tc.query)
		w, prob := egressblocked.ParseQuery(q, now)
		if tc.bad {
			if prob == nil {
				t.Errorf("%q: want a validation problem", tc.query)
			}
			if tc.overLimit && (prob.Limit == nil || prob.Observed == nil || prob.DocsURL == "") {
				t.Errorf("%q: a limit error must carry limit, observed and docs: %+v", tc.query, prob)
			}
			continue
		}
		if prob != nil {
			t.Fatalf("%q: %v", tc.query, prob.Detail)
		}
		if !w.Until.Equal(now) || w.Until.Sub(w.Since) != tc.window || w.Limit != tc.limit {
			t.Errorf("%q: got %+v", tc.query, w)
		}
	}
}
