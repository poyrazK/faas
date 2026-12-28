package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261027090017 — the seller registers a client without putting its
// secret on the command line, starts a customer's sign-in, and reads and
// ends what the customer connected.
func TestAgentConnections(t *testing.T) {
	when := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	connection := api.TenantConnection{ID: "con-1", Tenant: "ten-1", Provider: "linear", Scopes: []string{"read", "write"},
		State: "reconnect_required", Reason: "refresh_refused\x1b[31m", ConnectedAt: &when}
	cases := []struct {
		name, args     string
		wantCall, body string
		status         int
		answer         any
		wantCode       int
		out, notOut    []string
	}{
		{name: "clients", args: "agent oauth client list", wantCall: "GET /v1/oauth-clients",
			answer: api.OAuthClientList{Items: []api.OAuthClient{{ID: "cli-1", Provider: "linear", Name: "Seller", HasSecret: true, ReturnOrigins: []string{"https://a.example"}}},
				RedirectURI: "https://api.example/oauth/connections/callback"},
			out: []string{"cli-1", "Seller", "all", "stored", "https://a.example", "https://api.example/oauth/connections/callback"}},
		{name: "register", args: "agent oauth client create --provider linear --name Seller --client-id id --secret-env TEST_CLIENT_SECRET --return-origin https://a.example --return-origin https://b.example",
			wantCall: "POST /v1/oauth-clients", body: `{"provider":"linear","name":"Seller","client_id":"id","client_secret":"hunter2","return_origins":["https://a.example","https://b.example"]}`,
			answer: api.OAuthClient{ID: "cli-1", Provider: "linear"}, out: []string{"cli-1"}, notOut: []string{"hunter2"}},
		{name: "register without origins", args: "agent oauth client create --provider linear --name Seller --client-id id", wantCode: 1},
		{name: "register with an empty secret", args: "agent oauth client create --provider linear --name Seller --client-id id --secret-env TEST_UNSET_SECRET --return-origin https://a.example", wantCode: 1},
		{name: "delete", args: "agent oauth client delete cli-1 --yes", wantCall: "DELETE /v1/oauth-clients/cli-1", status: http.StatusNoContent, out: []string{"cli-1"}},
		{name: "delete unconfirmed", args: "agent oauth client delete cli-1 --non-interactive", wantCode: 1},
		{name: "list", args: "agent connection list --tenant ten-1 --limit 1", wantCall: "GET /v1/tenant-connections?limit=1&tenant=ten-1",
			answer: api.TenantConnectionList{Items: []api.TenantConnection{connection}, NextAfter: "con-1"},
			out:    []string{"con-1", "ten-1", "reconnect_required", "refresh_refused", "2026-12-22T12:00:00Z", "read,write", "--after con-1"}, notOut: []string{"\x1b"}},
		{name: "get", args: "agent connection get con-1", wantCall: "GET /v1/tenant-connections/con-1", answer: connection, out: []string{"con-1", "linear"}},
		{name: "start", args: "agent connection start --tenant ten-1 --provider linear --scope read --scope write --return-url https://a.example/done",
			wantCall: "POST /v1/tenant-connections", body: `{"tenant":"ten-1","provider":"linear","scopes":["read","write"],"return_url":"https://a.example/done"}`,
			answer: api.StartedTenantConnection{Connection: connection, URL: "https://api.example/oauth/connect?link=abc", ExpiresAt: when},
			out:    []string{"https://api.example/oauth/connect?link=abc", "2026-12-22T12:00:00Z"}},
		{name: "start without scopes", args: "agent connection start --tenant ten-1 --provider linear --return-url https://a.example/done", wantCode: 1},
		{name: "revoke", args: "agent connection revoke con-1 --yes", wantCall: "DELETE /v1/tenant-connections/con-1",
			answer: api.TenantConnection{ID: "con-1", State: "revoked"}, out: []string{"revoked"}},
		{name: "revoke unconfirmed", args: "agent connection revoke con-1 --json", wantCode: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var call, body string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				call, body = r.Method+" "+r.URL.String(), strings.TrimSpace(string(raw))
				w.Header().Set("Content-Type", "application/json")
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					return
				}
				_ = json.NewEncoder(w).Encode(tc.answer)
			}))
			defer srv.Close()
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_test_x")
			t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
			t.Setenv("TEST_CLIENT_SECRET", "hunter2")
			stderr, restoreErr := main.CaptureStderr(t)
			stdout, restoreOut := main.CaptureStdout(t)
			code := main.Run(strings.Fields(tc.args))
			restoreOut()
			restoreErr()
			out := stdout.String() + stderr.String()
			if code != tc.wantCode || call != tc.wantCall || body != tc.body {
				t.Fatalf("exit %d, call %q, body %s\n%s", code, call, body, out)
			}
			for _, want := range tc.out {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			for _, bad := range tc.notOut {
				if strings.Contains(out, bad) {
					t.Errorf("output has %q:\n%s", bad, out)
				}
			}
		})
	}
}
