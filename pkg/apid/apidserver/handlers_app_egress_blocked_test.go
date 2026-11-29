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

	if rec := e.Do(t, "GET", "/v1/apps/shop/egress/blocked?since=30d", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("since=30d status %d, want 400: %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, "GET", "/v1/apps/missing/egress/blocked", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown app status %d, want 404: %s", rec.Code, rec.Body)
	}
}
