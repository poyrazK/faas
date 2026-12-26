package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/sandboxconnector"
)

func TestRelayHandlerServesOnlyWhatIsOn(t *testing.T) {
	answer := func(status int) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
	}
	const bridge = "/v1/dev/bridges/x/connect"
	for _, tc := range []struct {
		dev, connectors http.Handler
		path            string
		want            int
	}{
		{answer(201), answer(202), bridge, 201},
		{answer(201), answer(202), sandboxconnector.ConnectPath, 202},
		{answer(201), answer(202), sandboxconnector.DialPath, 202},
		{answer(201), answer(202), "/internal/sandbox-connectors/x", 202},
		{nil, answer(202), bridge, 503},
		{answer(201), nil, sandboxconnector.ConnectPath, 503},
	} {
		w := httptest.NewRecorder()
		(&relayHandler{dev: tc.dev, connectors: tc.connectors}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.path, w.Code, tc.want)
		}
	}
}
