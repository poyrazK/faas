package main_test

// adr: 20261228185458 §5, §6 — the traffic log, the refusals and the
// suggested rules, as text and as the API's own JSON.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func serveSandboxTraffic(t *testing.T) *[]string {
	t.Helper()
	calls := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sandboxes" { // the lookup of a session by name
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		*calls = append(*calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sandboxes/11111111-1111-4111-8111-111111111111/traffic":
			_, _ = w.Write([]byte(`{"sandbox_id":"11111111-1111-4111-8111-111111111111","retention_days":7,"next_cursor":"c2","traffic":[
				{"minute":"2026-12-28T10:00:00Z","host":"api.github.com","port":443,"protocol":"tcp","result":"allowed","connections":3,"bytes_up":2048,"bytes_down":10,"would_refuse":true},
				{"minute":"2026-12-28T10:00:00Z","host":"2001:db8::1","port":53,"protocol":"udp","result":"allowed","connections":1,"bytes_up":1,"bytes_down":1},
				{"minute":"2026-12-28T10:00:00Z","host":"","port":0,"protocol":"tcp","result":"refused","connections":9,"bytes_up":0,"bytes_down":0}]}`))
		case "/v1/sandboxes/11111111-1111-4111-8111-111111111111/traffic/refusals":
			_, _ = w.Write([]byte(`{"sandbox_id":"11111111-1111-4111-8111-111111111111","retention_days":7,"refusals":[{"at":"2026-12-28T10:00:01Z","host":"evil.example","port":0,"reason":"policy"},
				{"at":"2026-12-28T10:00:02Z","host":"","port":443,"protocol":"tcp","reason":"no_hostname"},
				{"at":"2026-12-28T10:00:03Z","host":"8.8.8.8","port":3478,"protocol":"udp","reason":"policy"}]}`))
		case "/v1/sandboxes/11111111-1111-4111-8111-111111111111/network":
			_, _ = w.Write([]byte(`{"sandbox_id":"11111111-1111-4111-8111-111111111111","revision":2,"applied":"now","network":{"mode":"web","enforcement":"report","reported":{"allow":["github.com"],"deny":[]}},"credentials":[]}`))
		case "/v1/sandboxes/11111111-1111-4111-8111-111111111111/egress/suggestion":
			_, _ = w.Write([]byte(`{"sandbox_id":"11111111-1111-4111-8111-111111111111","allow":["api.github.com","db.example.com:5432"],"widened":false,"incomplete":true,
				"destinations":[{"host":"api.github.com","port":443,"protocol":"tcp","connections":3,"bytes_up":2048,"bytes_down":10}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return calls
}

func TestSandboxTrafficCommands(t *testing.T) {
	calls := serveSandboxTraffic(t)
	for _, tc := range []struct {
		args []string
		call string
		want []string
	}{
		{[]string{"sandbox", "session", "traffic", "list", "11111111-1111-4111-8111-111111111111", "--limit", "3", "--cursor", "c1"}, "GET /v1/sandboxes/11111111-1111-4111-8111-111111111111/traffic?cursor=c1&limit=3",
			[]string{"api.github.com:443", "allowed (would refuse)", "[2001:db8::1]:53/udp", "(other hosts)", "--cursor c2"}},
		{[]string{"sandbox", "session", "traffic", "list", "11111111-1111-4111-8111-111111111111", "--refusals"}, "GET /v1/sandboxes/11111111-1111-4111-8111-111111111111/traffic/refusals",
			[]string{"2026-12-28T10:00:01Z  evil.example ", "policy", "(no hostname)", "8.8.8.8:3478/udp"}},
		{[]string{"sandbox", "session", "network", "suggest", "11111111-1111-4111-8111-111111111111"}, "GET /v1/sandboxes/11111111-1111-4111-8111-111111111111/egress/suggestion",
			[]string{"api.github.com:443", "do not cover every destination", "network update 11111111-1111-4111-8111-111111111111 --allow api.github.com --allow db.example.com:5432 --report-only"}},
		{[]string{"sandbox", "session", "network", "update", "11111111-1111-4111-8111-111111111111", "--allow", "github.com", "--report-only"}, "PATCH /v1/sandboxes/11111111-1111-4111-8111-111111111111/network",
			[]string{"revision 2 applies now", "reported, not enforced:", "allow github.com"}},
		// The spelling from before network had two commands.
		{[]string{"sandbox", "session", "network", "11111111-1111-4111-8111-111111111111", "--allow", "github.com"}, "PATCH /v1/sandboxes/11111111-1111-4111-8111-111111111111/network", []string{"revision 2"}},
	} {
		*calls = nil
		out, restore := main.CaptureStdout(t)
		code := main.Run(tc.args)
		restore()
		if code != 0 || len(*calls) != 1 || (*calls)[0] != tc.call {
			t.Fatalf("%v: exit %d, calls %v", tc.args, code, *calls)
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v: no %q in\n%s", tc.args, want, out.String())
			}
		}
	}
}

func TestSandboxTrafficCommandsJSON(t *testing.T) {
	serveSandboxTraffic(t)
	for _, tc := range []struct {
		args []string
		key  string
	}{
		{[]string{"sandbox", "session", "traffic", "list", "11111111-1111-4111-8111-111111111111", "--json"}, "traffic"},
		{[]string{"sandbox", "session", "traffic", "list", "11111111-1111-4111-8111-111111111111", "--refusals", "--json"}, "refusals"},
		{[]string{"sandbox", "session", "network", "suggest", "11111111-1111-4111-8111-111111111111", "--json"}, "allow"},
	} {
		out, restore := main.CaptureStdout(t)
		code := main.Run(tc.args)
		restore()
		var got map[string]any
		if err := json.Unmarshal([]byte(out.String()), &got); err != nil || code != 0 || got["sandbox_id"] != "11111111-1111-4111-8111-111111111111" {
			t.Fatalf("%v: exit %d, %v\n%s", tc.args, code, err, out.String())
		}
		if list, _ := got[tc.key].([]any); len(list) == 0 {
			t.Errorf("%v: %s is empty in %s", tc.args, tc.key, out.String())
		}
	}
}
