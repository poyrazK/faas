package apidserver

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r86: an app that requires authentication must choose a realtime
// auth mode; an endpoint no longer silently defaults to public.
func TestRealtimeCreateOnProtectedAppNeedsAuthMode(t *testing.T) {
	e := setup(t, api.PlanPro)
	appID := mustSeedApp(t, e, "rt-protected")
	on := true
	if _, err := e.store.UpdateApp(t.Context(), appID, state.UpdateAppParams{RequireAuthn: &on, SetRequireAuthn: true}); err != nil {
		t.Fatal(err)
	}
	req := api.CreateManagedRealtimeEndpointRequest{CallbackURL: "https://example.com/callback", CallbackAuthToken: "callback-secret"}
	rec := e.do(t, http.MethodPost, "/v1/apps/rt-protected/realtime/endpoints", req, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "requires authentication") {
		t.Fatalf("implicit public endpoint on a protected app = %d %s; want 400", rec.Code, rec.Body)
	}
	req.AuthMode = api.RealtimeAuthModeNone
	if rec := e.do(t, http.MethodPost, "/v1/apps/rt-protected/realtime/endpoints", req, nil); rec.Code != http.StatusCreated {
		t.Fatalf("explicit none = %d %s; want 201", rec.Code, rec.Body)
	}
}
