// adr: 371 — egress flow log lookup.
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestParseEgressFlowFilter(t *testing.T) {
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	parse := func(query string) (state.EgressFlowFilter, *api.Problem) {
		return apidserver.ParseEgressFlowFilter(httptest.NewRequest(http.MethodGet, "/v1/admin/egress-flows?"+query, nil), now)
	}
	f, prob := parse("")
	if prob != nil || !f.To.Equal(now) || !f.From.Equal(now.Add(-24*time.Hour)) || f.Limit != 200 || f.Remote.IsValid() {
		t.Fatalf("defaults = %+v, %v", f, prob)
	}
	if f.Blocked != nil {
		t.Fatalf("default verdict filter = %v, want both", *f.Blocked)
	}
	if f, prob = parse("verdict=blocked"); prob != nil || f.Blocked == nil || !*f.Blocked {
		t.Fatalf("verdict=blocked = %+v, %v", f, prob)
	}
	if f, prob = parse("verdict=allowed"); prob != nil || f.Blocked == nil || *f.Blocked {
		t.Fatalf("verdict=allowed = %+v, %v", f, prob)
	}
	if f, prob = parse("remote=198.51.100.10"); prob != nil || f.Remote != netip.MustParsePrefix("198.51.100.10/32") {
		t.Fatalf("host remote = %v, %v", f.Remote, prob)
	}
	if f, prob = parse("remote=198.51.100.7/24&account_id=acct-1&limit=5"); prob != nil ||
		f.Remote != netip.MustParsePrefix("198.51.100.0/24") || f.AccountID != "acct-1" || f.Limit != 5 {
		t.Fatalf("cidr + account + limit = %+v, %v", f, prob)
	}
	if f, prob = parse("source=192.0.2.42"); prob != nil || f.Source != netip.MustParseAddr("192.0.2.42") {
		t.Fatalf("source = %v, %v", f.Source, prob)
	}
	for _, bad := range []string{
		"source=192.0.2.0/24", "source=2001:db8::1",
		"remote=not-an-ip", "from=yesterday", "from=2026-09-29T13:00:00Z",
		"from=2026-07-01T00:00:00Z", "limit=0", "limit=1001", "verdict=dropped",
	} {
		if _, prob := parse(bad); prob == nil || prob.Code != api.CodeValidation {
			t.Errorf("%q: problem = %v, want validation", bad, prob)
		}
	}
}

func TestAdminEgressFlows_LookupByAddress(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	mem := (*e.Store())
	at := (*apidserver.TimeNow)().UTC().Add(-time.Hour)
	if err := mem.InsertEgressFlows(context.Background(), []state.EgressFlowRecord{
		{ObservedAt: at, NodeName: "fsn-2", AccountID: "acct-1", AppID: "app-1", InstanceID: "i-1",
			RemoteIP: netip.MustParseAddr("198.51.100.10"), RemotePort: 443},
		{ObservedAt: at, NodeName: "fsn-2", AccountID: "acct-2", AppID: "app-2", InstanceID: "i-2",
			RemoteIP: netip.MustParseAddr("203.0.113.5"), RemotePort: 443},
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/egress-flows?remote=198.51.100.0/24", nil)
	e.AddAdminSession(t, req)
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var resp api.EgressFlowLogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Flows) != 1 || resp.Flows[0].AccountID != "acct-1" || resp.Flows[0].RemoteIP != "198.51.100.10" ||
		resp.Flows[0].RemotePort != 443 || resp.Flows[0].Node != "fsn-2" || resp.Truncated {
		t.Fatalf("response = %+v, want the one acct-1 flow", resp)
	}
	if resp.Flows[0].Protocol != "tcp" || resp.Flows[0].Blocked {
		t.Fatalf("allowed flow = %+v, want tcp and not blocked", resp.Flows[0])
	}
}

func TestAdminEgressFlows_BlockedVerdict(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	mem := (*e.Store())
	at := (*apidserver.TimeNow)().UTC().Add(-time.Hour)
	if err := mem.InsertEgressFlows(context.Background(), []state.EgressFlowRecord{
		{ObservedAt: at, NodeName: "bhs-2", AccountID: "acct-1", AppID: "app-1", InstanceID: "i-1",
			RemoteIP: netip.MustParseAddr("198.51.100.10"), RemotePort: 443},
		{ObservedAt: at, NodeName: "bhs-2", AccountID: "acct-1", AppID: "app-1", InstanceID: "i-1",
			RemoteIP: netip.MustParseAddr("10.0.0.5"), RemotePort: 161, Protocol: "udp", Blocked: true},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		verdict string
		want    []string
	}{{"blocked", []string{"10.0.0.5"}}, {"allowed", []string{"198.51.100.10"}}, {"", []string{"198.51.100.10", "10.0.0.5"}}} {
		req := httptest.NewRequest(http.MethodGet, "/v1/admin/egress-flows?account_id=acct-1&verdict="+tc.verdict, nil)
		e.AddAdminSession(t, req)
		rec := httptest.NewRecorder()
		(*e.H()).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: status %d: %s", tc.verdict, rec.Code, rec.Body)
		}
		var resp api.EgressFlowLogResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range resp.Flows {
			got = append(got, f.RemoteIP)
			if f.Blocked != (f.RemoteIP == "10.0.0.5") {
				t.Fatalf("%q: flow %+v has the wrong verdict", tc.verdict, f)
			}
		}
		if len(got) != len(tc.want) {
			t.Fatalf("%q: flows = %v, want %v", tc.verdict, got, tc.want)
		}
	}
	blocked := httptest.NewRequest(http.MethodGet, "/v1/admin/egress-flows?verdict=blocked", nil)
	e.AddAdminSession(t, blocked)
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, blocked)
	var resp api.EgressFlowLogResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Flows) != 1 ||
		resp.Flows[0].Protocol != "udp" || resp.Flows[0].RemotePort != 161 {
		t.Fatalf("blocked flow = %+v, %v", resp, err)
	}
}

func TestAdminEgressFlows_NonOperatorForbidden(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "allowed@example.com", "intruder@example.com")
	rec := httptest.NewRecorder()
	(*e.S()).RequireOperator((*e.S()).ListEgressFlows)(rec, httptest.NewRequest(http.MethodGet, "/v1/admin/egress-flows", nil), (*e.Acct()))
	apidserver.AssertProblem(t, rec, http.StatusForbidden, "admin_required")
}

// The source filter answers "who used static egress address X" from the
// flows that left from it (ADR-20261128090000).
func TestAdminEgressFlows_LookupBySource(t *testing.T) {
	e := apidserver.NewIssueCreditEnv(t, api.ScopesAdminOnly, "ops@example.com", "ops@example.com")
	mem := (*e.Store())
	at := (*apidserver.TimeNow)().UTC().Add(-time.Hour)
	if err := mem.InsertEgressFlows(context.Background(), []state.EgressFlowRecord{
		{ObservedAt: at, NodeName: "bhs-2", AccountID: "acct-1", AppID: "app-1", InstanceID: "i-1",
			RemoteIP: netip.MustParseAddr("198.51.100.10"), RemotePort: 443, SourceIP: netip.MustParseAddr("192.0.2.42")},
		{ObservedAt: at, NodeName: "bhs-2", AccountID: "acct-2", AppID: "app-2", InstanceID: "i-2",
			RemoteIP: netip.MustParseAddr("198.51.100.10"), RemotePort: 443},
	}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/egress-flows?source=192.0.2.42", nil)
	e.AddAdminSession(t, req)
	rec := httptest.NewRecorder()
	(*e.H()).ServeHTTP(rec, req)
	var resp api.EgressFlowLogResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if len(resp.Flows) != 1 || resp.Flows[0].AppID != "app-1" || resp.Flows[0].SourceIP != "192.0.2.42" {
		t.Fatalf("response = %+v, want the one app-1 flow from 192.0.2.42", resp)
	}
}
