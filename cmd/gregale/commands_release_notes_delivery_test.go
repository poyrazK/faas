package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adr: 20261229180000
func TestReleaseNotesDelivery(t *testing.T) {
	enabled, body := false, ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop/release-notes-delivery" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodDelete:
			enabled = false
			w.WriteHeader(http.StatusNoContent)
			return
		case http.MethodPut:
			enabled = true
			var req struct {
				NotifyChannels []string `json:"notify_channels"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.NotifyChannels == nil {
				t.Errorf("request %+v: %v", req, err)
			}
			body = strings.Join(req.NotifyChannels, "+")
		}
		if !enabled {
			_, _ = w.Write([]byte(`{"app":"shop","enabled":false,"notify_channels":[],"webhooks":0}`))
			return
		}
		_, _ = w.Write([]byte(`{"app":"shop","enabled":true,"notify_channels":["team"],"webhooks":1,
"last":{"deployment_id":"d","revision":4,"state":"sent","sent_at":"2026-12-29T10:00:00Z","channel_state":"failed","channel_error":"team: 404"}}`))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "t")
	for _, tc := range []struct {
		args       []string
		code       int
		want, sent string
	}{
		{nil, 0, "are not sent anywhere", ""},
		{[]string{"--notify", "team, ops"}, 0, "go to team, 1 webhook(s)", "team+ops"},
		{[]string{"--webhooks"}, 0, "v4 did not reach a channel: team: 404", ""},
		{[]string{"--off"}, 0, "are not sent anywhere", ""},
		{[]string{"--off", "--webhooks"}, 1, "usage:", ""},
		{[]string{"--notify", " "}, 1, "usage:", ""},
	} {
		body = ""
		code, stdout, stderr := runCLI(t, append([]string{"release", "notes-delivery", "--app", "shop"}, tc.args...)...)
		if code != tc.code || !strings.Contains(stdout+stderr, tc.want) || body != tc.sent {
			t.Errorf("%v: exit %d, sent %q, output:\n%s%s", tc.args, code, body, stdout, stderr)
		}
	}
}
