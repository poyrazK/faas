package main_test

// adr: 20270101075000 — the private calls of a session and of an app, as text
// and as the API's own JSON.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxCallsCommands(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sandboxes" { // the lookup of a session by name
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(map[string]string{
			"/v1/sandboxes/sb-1/private-calls": `{"sandbox_id":"sb-1","retention_days":7,"next_cursor":"c2","calls":[
				{"minute":"2027-01-01T10:00:00Z","direction":"out","kind":"app","peer":"billing","peer_id":"a","environment":"production","port":80,"result":"allowed","calls":3,"responses_2xx":2,"responses_5xx":1,"bytes_up":2048,"bytes_down":10},
				{"minute":"2027-01-01T10:00:00Z","direction":"in","kind":"sandbox","peer":"","peer_id":"sb-9","port":5432,"result":"failed","calls":1},
				{"minute":"2027-01-01T10:00:00Z","direction":"out","kind":"app","peer":"","port":0,"result":"refused","calls":9}]}`,
			"/v1/sandboxes/sb-1/private-calls/refusals": `{"sandbox_id":"sb-1","retention_days":7,"refusals":[
				{"at":"2027-01-01T10:00:01Z","direction":"out","kind":"connector","peer":"orders.office","port":5432,"reason":"not_connected","attempts":4}]}`,
			"/v1/apps/billing/sandbox-calls": `{"app":"billing","calls":[
				{"minute":"2027-01-01T10:00:00Z","direction":"in","sandbox_id":"sb-1","environment":"production","port":80,"result":"allowed","calls":3,"responses_2xx":3}]}`,
			"/v1/apps/billing/sandbox-calls/refusals": `{"app":"billing","refusals":[]}`,
		}[r.URL.Path]))
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	run := func(args []string) string {
		t.Helper()
		calls = nil
		out, restore := main.CaptureStdout(t)
		code := main.Run(args)
		restore()
		if code != 0 || len(calls) != 1 {
			t.Fatalf("%v: exit %d, calls %v", args, code, calls)
		}
		return out.String()
	}
	for _, tc := range []struct {
		args []string
		call string
		want []string
	}{
		{[]string{"sandbox", "session", "calls", "list", "sb-1", "--limit", "3", "--cursor", "c1"}, "GET /v1/sandboxes/sb-1/private-calls?cursor=c1&limit=3",
			[]string{"to app billing in production, port 80", "allowed  2xx 2  3xx 0  4xx 0  5xx 1", "from sandbox sb-9, port 5432", "to app (others)", "--cursor c2"}},
		{[]string{"sandbox", "session", "calls", "list", "sb-1", "--refusals"}, "GET /v1/sandboxes/sb-1/private-calls/refusals",
			[]string{"to connector orders.office, port 5432", "not_connected (4 times)"}},
		{[]string{"app", "billing", "network", "sandbox-calls"}, "GET /v1/apps/billing/sandbox-calls", []string{"from sandbox sb-1 in production, port 80", "2xx 3"}},
		{[]string{"app", "network", "sandbox-calls", "billing", "--refusals"}, "GET /v1/apps/billing/sandbox-calls/refusals", nil},
	} {
		out := run(tc.args)
		if calls[0] != tc.call {
			t.Errorf("%v called %s", tc.args, calls[0])
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%v: no %q in\n%s", tc.args, want, out)
			}
		}
	}
	for key, args := range map[string][]string{"calls": {"app", "billing", "network", "sandbox-calls", "--json"}, "refusals": {"sandbox", "session", "calls", "list", "sb-1", "--refusals", "--json"}} {
		var got map[string]any
		if err := json.Unmarshal([]byte(run(args)), &got); err != nil || got[key] == nil {
			t.Errorf("%v: %v %v", args, got, err)
		}
	}
}
