package egressblocked_test

import (
	"net/netip"
	"net/url"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/egressblocked"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestExplain(t *testing.T) {
	base := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 3}
	allowlisted := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 3,
		Allowlist: []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}}
	withPort := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 3, Ports: []int{8443}}
	full := egressblocked.Settings{Slug: "shop", ExtraPortsMax: 1, Ports: []int{5432}}
	free := egressblocked.Settings{Slug: "shop"}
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
		})
	}
}

func TestBuildGroupsByDestination(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	rec := func(ago time.Duration, ip string, port uint16, proto string, blocked bool) state.EgressFlowRecord {
		return state.EgressFlowRecord{ObservedAt: now.Add(-ago), RemoteIP: netip.MustParseAddr(ip), RemotePort: port, Protocol: proto, Blocked: blocked}
	}
	rows := []state.EgressFlowRecord{
		rec(time.Minute, "198.51.100.25", 25, "tcp", true),
		rec(3*time.Hour, "198.51.100.25", 25, "tcp", true),
		rec(2*time.Hour, "172.16.0.5", 22, "", true),
		rec(30*time.Minute, "192.0.2.10", 443, "tcp", false),
		rec(5*time.Hour, "192.0.2.10", 161, "udp", true),
	}
	out := egressblocked.Build(egressblocked.Input{Settings: egressblocked.Settings{Slug: "shop"}, Rows: rows,
		Since: now.Add(-24 * time.Hour), Until: now, RowLimit: 1000})
	if out.App != "shop" || out.Truncated {
		t.Fatalf("header = %+v", out)
	}
	if len(out.Destinations) != 3 {
		t.Fatalf("destinations = %+v", out.Destinations)
	}
	smtp := out.Destinations[0]
	if smtp.RemotePort != 25 || smtp.Attempts != 2 || !smtp.FirstSeen.Equal(now.Add(-3*time.Hour)) || !smtp.LastSeen.Equal(now.Add(-time.Minute)) {
		t.Fatalf("smtp group = %+v", smtp)
	}
	if out.Destinations[1].Protocol != "tcp" || out.Destinations[1].Reason != api.EgressBlockedReasonInternal {
		t.Fatalf("internal group = %+v", out.Destinations[1])
	}
	if out.Destinations[2].Reason != api.EgressBlockedReasonNonTCP {
		t.Fatalf("udp group = %+v", out.Destinations[2])
	}

	limited := egressblocked.Build(egressblocked.Input{Settings: egressblocked.Settings{Slug: "shop"}, Rows: rows, Limit: 1})
	if len(limited.Destinations) != 1 || !limited.Truncated {
		t.Fatalf("limit not applied: %+v", limited)
	}
	full := egressblocked.Build(egressblocked.Input{Settings: egressblocked.Settings{Slug: "shop"}, Rows: rows, RowLimit: len(rows)})
	if !full.Truncated {
		t.Fatal("a full row read must mark the report truncated")
	}
}

func TestParseQuery(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		query  string
		window time.Duration
		limit  int
		bad    bool
	}{
		{"", 24 * time.Hour, api.AppBlockedEgressDestinationsDefault, false},
		{"since=90m&limit=10", 90 * time.Minute, 10, false},
		{"since=7d", 7 * 24 * time.Hour, api.AppBlockedEgressDestinationsDefault, false},
		{"since=8d", 0, 0, true},
		{"since=-1h", 0, 0, true},
		{"since=soon", 0, 0, true},
		{"limit=0", 0, 0, true},
		{"limit=201", 0, 0, true},
	}
	for _, tc := range cases {
		q, _ := url.ParseQuery(tc.query)
		w, prob := egressblocked.ParseQuery(q, now)
		if tc.bad {
			if prob == nil {
				t.Errorf("%q: want a validation problem", tc.query)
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
