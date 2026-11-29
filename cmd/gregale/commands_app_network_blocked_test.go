package main_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func blockedSMTP() api.AppBlockedEgressDestination {
	at := time.Date(2026, 11, 29, 11, 59, 0, 0, time.UTC)
	return api.AppBlockedEgressDestination{RemoteIP: "198.51.100.25", RemotePort: 25, Protocol: "tcp", Attempts: 3,
		FirstSeen: at.Add(-time.Hour), LastSeen: at, Reason: api.EgressBlockedReasonMailPort,
		Detail: "Port 25 (SMTP) is closed on every plan.", Fix: "Use 465 or 587.",
		FixCommand: "gregale app demo egress-allowlist add <provider-cidr>"}
}

func doctorCheck(t *testing.T, snapshot main.AppNetworkSnapshot, name string) main.AppNetworkCheck {
	t.Helper()
	report := main.BuildAppNetworkDoctorReport(snapshot, time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC))
	for _, c := range report.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s check in %+v", name, report.Checks)
	return main.AppNetworkCheck{}
}

func TestDoctorBlockedEgressCheck(t *testing.T) {
	base := main.AppNetworkSnapshot{App: main.AppNetworkApp{Slug: "demo"}}
	cases := []struct {
		name    string
		blocked main.AppNetworkBlockedEgress
		status  string
		want    []string
	}{
		{"unreadable", main.AppNetworkBlockedEgress{Error: "boom"}, "skipped", []string{"boom"}},
		{"none", main.AppNetworkBlockedEgress{Available: true}, "ok", nil},
		{"blocked", main.AppNetworkBlockedEgress{Available: true, Destinations: []api.AppBlockedEgressDestination{blockedSMTP()}, Total: 1}, "warn",
			[]string{"1 destination(s)", "tcp 198.51.100.25:25 (mail_port)", "`gregale app demo egress-allowlist add <provider-cidr>`", "gregale app demo network blocked"}},
		{"truncated counts the total", main.AppNetworkBlockedEgress{Available: true, Destinations: []api.AppBlockedEgressDestination{blockedSMTP()}, Total: 120, Truncated: true}, "warn",
			[]string{"120 destination(s)", "and 119 more"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := base
			s.BlockedEgress = tc.blocked
			c := doctorCheck(t, s, "blocked-egress")
			if c.Status != tc.status {
				t.Fatalf("status = %q, want %q (%+v)", c.Status, tc.status, c)
			}
			all := c.Detail + " " + c.Observed + " " + c.Remediation
			for _, w := range tc.want {
				if !strings.Contains(all, w) {
					t.Fatalf("check %+v lacks %q", c, w)
				}
			}
		})
	}
}

func TestRenderAppBlockedEgress(t *testing.T) {
	var buf bytes.Buffer
	main.RenderAppBlockedEgress(&buf, "demo", "24h", api.AppBlockedEgressResponse{
		Destinations: []api.AppBlockedEgressDestination{blockedSMTP()}, Total: 4, Truncated: true})
	out := buf.String()
	for _, w := range []string{"tcp 198.51.100.25:25  mail_port  attempts=3", "why: Port 25", "run: gregale app demo egress-allowlist add", "Showing 1 of 4 blocked destinations"} {
		if !strings.Contains(out, w) {
			t.Fatalf("output lacks %q:\n%s", w, out)
		}
	}
	buf.Reset()
	main.RenderAppBlockedEgress(&buf, "demo", "1h", api.AppBlockedEgressResponse{})
	if !strings.Contains(buf.String(), "No blocked outbound connections for demo in the last 1h") {
		t.Fatalf("empty output = %q", buf.String())
	}
}
