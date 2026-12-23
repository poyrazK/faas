// adr: 20261121170000
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Amendment 7: a route split's route app gets no public TCP or UDP port.
// apid says why (409 route_split_route_app) and reserves nothing.
func TestRouteAppGetsNoRawListener(t *testing.T) {
	h, key, store, acct := buildTestServer(t)
	ctx := context.Background()
	source, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", RAMMB: 256, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	manifest := state.AppManifest{Ports: []api.WorkloadPort{
		{Name: "tcp-5432", Port: 5432, Protocol: api.WorkloadPortTCP},
		{Name: "dns", Port: 5353, Protocol: api.WorkloadPortUDP},
	}}
	route, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop-exports", RAMMB: 256, Status: state.AppActive, Manifest: manifest})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkRouteApp(ctx, route.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, body string }{
		{"/v1/apps/shop-exports/tcp-listeners", `{"name":"tcp-5432","guest_port":5432}`},
		{"/v1/apps/shop-exports/udp-listeners", `{"name":"dns","guest_port":5353}`},
	} {
		r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var problem api.Problem
		_ = json.Unmarshal(w.Body.Bytes(), &problem)
		if w.Code != http.StatusConflict || problem.Code != api.CodeRouteSplitRouteApp || !strings.Contains(problem.Detail, "shop-exports") {
			t.Fatalf("POST %s: %d %s, want 409 %s", tc.path, w.Code, w.Body.String(), api.CodeRouteSplitRouteApp)
		}
	}
	tcp, err := store.ListTCPListenersForApp(ctx, route.ID)
	if err != nil || len(tcp) != 0 {
		t.Fatalf("TCP listeners reserved: %+v, %v", tcp, err)
	}
	udp, err := store.ListUDPListenersForApp(ctx, route.ID)
	if err != nil || len(udp) != 0 {
		t.Fatalf("UDP listeners reserved: %+v, %v", udp, err)
	}
}
