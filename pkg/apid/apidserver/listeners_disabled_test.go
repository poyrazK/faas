package apidserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r182: an installation whose edge runs no public listeners accepted
// new ones and handed out ports nothing listened on.
func TestCreateListenerRefusedWhenTheEdgeRunsNone(t *testing.T) {
	store := state.NewMemStore()
	ctx := context.Background()
	acct, err := store.CreateAccount(ctx, "listeners-off@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	key, hash, _ := api.GenerateAPIKey()
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "test", api.ScopesAdminOnly); err != nil {
		t.Fatal(err)
	}
	manifest := state.AppManifest{Ports: []api.WorkloadPort{{Name: "dns", Port: 5353, Protocol: api.WorkloadPortUDP}, {Name: "echo", Port: 9000, Protocol: api.WorkloadPortTCP}}}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "edge-off", RAMMB: 256, Status: state.AppActive, Manifest: manifest})
	if err != nil {
		t.Fatal(err)
	}
	h := apidserver.NewServer(store, apidserver.DiscardLogger(), "gregale.dev", apidserver.NoopNotifier{}).Handler()
	for path, body := range map[string]string{
		"tcp-listeners": `{"name":"echo","guest_port":9000}`,
		"udp-listeners": `{"name":"dns","guest_port":5353}`,
	} {
		for method, want := range map[string]int{http.MethodPost: http.StatusNotImplemented, http.MethodGet: http.StatusOK} {
			req := httptest.NewRequest(method, "/v1/apps/edge-off/"+path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != want || method == http.MethodPost && !strings.Contains(rec.Body.String(), api.CodeNotImplemented) {
				t.Errorf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), want)
			}
		}
	}
	if rows, err := store.ListUDPListenersForApp(ctx, app.ID); err != nil || len(rows) != 0 {
		t.Fatalf("a refused create reserved %+v, %v", rows, err)
	}
}
