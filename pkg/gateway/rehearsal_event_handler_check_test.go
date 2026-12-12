package gateway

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

type fixtureAcknowledgmentGatewayStore struct {
	RehearsalPlatformAPIStore
	t           *testing.T
	contained   bool
	settlements int
}

func (s *fixtureAcknowledgmentGatewayStore) ScenarioRehearsalNetworkPolicy(_ context.Context, id string) (state.ScenarioRehearsalNetworkPolicy, bool, error) {
	if id != "sandbox-app" {
		s.t.Fatalf("unexpected caller %s", id)
	}
	return state.ScenarioRehearsalNetworkPolicy{RunID: "check-run"}, s.contained, nil
}

func (s *fixtureAcknowledgmentGatewayStore) AppByID(_ context.Context, id string) (state.App, error) {
	return state.App{ID: id, Slug: "dev-invoices"}, nil
}

func (s *fixtureAcknowledgmentGatewayStore) ReleaseEventHandlerFixtureAcknowledgment(_ context.Context, app, run, slug, id, token, action string, result json.RawMessage) (api.EventAcknowledgmentStatus, error) {
	if app != "sandbox-app" || run != "check-run" || slug != "dev-invoices" ||
		id != "680812af-443c-4de9-8be6-521ddf321b86" || token != "fixture-token" ||
		action != "complete" || string(result) != `{"recorded":true}` {
		s.t.Fatalf("unexpected fixture settlement: %q %q %q %q %q %q %s", app, run, slug, id, token, action, result)
	}
	s.settlements++
	return api.EventAcknowledgmentStatus{}, nil
}

func TestRehearsalPlatformAPIFixtureAcknowledgment(t *testing.T) {
	store := &fixtureAcknowledgmentGatewayStore{t: t}
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	handler := WithRehearsalPlatformAPI(next, func(context.Context, string) (string, error) { return "sandbox-app", nil }, store)
	path := "/v1/apps/self/event-deliveries/680812af-443c-4de9-8be6-521ddf321b86/acknowledgment/complete"
	const body = `{"token":"fixture-token","result":{"recorded":true}}`
	for _, tc := range []struct {
		host      string
		contained bool
		status    int
	}{
		{"api.gregale.dev", true, http.StatusTeapot},
		{api.ScenarioPlatformAPIHost, false, http.StatusTeapot},
		{api.ScenarioPlatformAPIHost, true, http.StatusOK},
	} {
		store.contained = tc.contained
		r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("%s contained=%t got %d %s", tc.host, tc.contained, w.Code, w.Body)
		}
	}
	if store.settlements != 1 {
		t.Fatalf("fixture settlements = %d", store.settlements)
	}
}
