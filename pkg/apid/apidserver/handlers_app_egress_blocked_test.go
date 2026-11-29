package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestAppBlockedEgress returns only the caller's own app's blocked rows,
// grouped and explained.
func TestAppBlockedEgress(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, e, "shop")
	otherAppID := apidserver.MustSeedApp(t, e, "other")
	acct := (*e.Acct()).ID
	at := (*apidserver.TimeNow)().UTC().Add(-time.Hour)
	row := func(acctID, app, ip string, port uint16, blocked bool) state.EgressFlowRecord {
		return state.EgressFlowRecord{ObservedAt: at, NodeName: "bhs-2", AccountID: acctID, AppID: app, InstanceID: "i-1",
			RemoteIP: netip.MustParseAddr(ip), RemotePort: port, Blocked: blocked}
	}
	mem := (*e.Store())
	if err := mem.InsertEgressFlows(context.Background(), []state.EgressFlowRecord{
		row(acct, appID, "198.51.100.25", 25, true),
		row(acct, appID, "198.51.100.25", 25, true),
		row(acct, appID, "192.0.2.10", 443, false),
		row(acct, otherAppID, "172.16.0.5", 22, true),
		row("someone-else", appID, "203.0.113.7", 8443, true),
	}); err != nil {
		t.Fatal(err)
	}

	rec := e.Do(t, "GET", "/v1/apps/shop/egress/blocked?since=7d", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var resp api.AppBlockedEgressResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.App != "shop" || len(resp.Destinations) != 1 {
		t.Fatalf("response = %+v", resp)
	}
	d := resp.Destinations[0]
	if d.RemoteIP != "198.51.100.25" || d.RemotePort != 25 || d.Attempts != 2 || d.Reason != api.EgressBlockedReasonMailPort {
		t.Fatalf("destination = %+v", d)
	}
	for _, d := range resp.Destinations {
		if d.RemoteIP == "203.0.113.7" || d.RemoteIP == "172.16.0.5" {
			t.Fatalf("leaked another app's row: %+v", d)
		}
	}

	// A second destination: limit=1 returns the most recent one and the
	// total, marked truncated.
	if err := mem.InsertEgressFlows(context.Background(), []state.EgressFlowRecord{
		{ObservedAt: at.Add(-time.Hour), AccountID: acct, AppID: appID, InstanceID: "i-2",
			RemoteIP: netip.MustParseAddr("192.0.2.10"), RemotePort: 8443, Blocked: true},
	}); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "GET", "/v1/apps/shop/egress/blocked?limit=1", nil, nil)
	var limited api.AppBlockedEgressResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &limited); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("limit=1: %d %s", rec.Code, rec.Body)
	}
	if len(limited.Destinations) != 1 || limited.Total != 2 || !limited.Truncated || limited.Destinations[0].RemotePort != 25 {
		t.Fatalf("limit=1 response = %+v", limited)
	}

	rec = e.Do(t, "GET", "/v1/apps/shop/egress/blocked?since=30d", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("since=30d status %d, want 400: %s", rec.Code, rec.Body)
	}
	var prob api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil || prob.Limit == nil || *prob.Limit != 168 || prob.Observed == nil || *prob.Observed != 720 {
		t.Fatalf("since=30d problem = %+v (%v)", prob, err)
	}
	if rec := e.Do(t, "GET", "/v1/apps/missing/egress/blocked", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown app status %d, want 404: %s", rec.Code, rec.Body)
	}
}
