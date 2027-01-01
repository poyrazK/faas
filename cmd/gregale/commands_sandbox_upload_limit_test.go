package main_test

// adr: 20270101090000 — --upload-limit on a session and a policy, and
// `gregale sandbox network alerts`; bad input is refused before any request.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxUploadLimitCommands(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		switch {
		case r.Method == http.MethodPatch:
			_, _ = io.WriteString(w, `{"sandbox_id":"11111111-1111-4111-8111-111111111111","revision":2,"applied":"live","network":{"mode":"web","upload_limit_mb":2048},"credentials":[]}`)
		case strings.HasPrefix(r.URL.Path, "/v1/sandboxes/"):
			_, _ = io.WriteString(w, `{"id":"11111111-1111-4111-8111-111111111111","state":"ready","network":{"mode":"web","upload_limit_mb":500,"upload":{"sent_bytes":524288000,"limit_reached_at":"2027-01-01T00:00:00Z"}}}`)
		case r.URL.Path == "/v1/sandbox-network-alerts":
			_, _ = io.WriteString(w, `{"refusals":50}`)
		default:
			_, _ = io.WriteString(w, `{"name":"ci","allow":[],"deny":[],"upload_limit_mb":500,"enforcement":"enforce","revision":1,"sandboxes":{"active":0,"pending":0}}`)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	run := func(args ...string) (int, string) {
		out, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox"}, args...))
		restore()
		return code, out.String()
	}
	for _, tc := range []struct {
		args []string
		out  string
		want string
	}{
		{[]string{"session", "get", "11111111-1111-4111-8111-111111111111"}, "500.0 MiB of 500.0 MiB sent; limit reached", "GET /v1/sandboxes/11111111-1111-4111-8111-111111111111"},
		{[]string{"session", "network", "update", "11111111-1111-4111-8111-111111111111", "--upload-limit", "2GB"}, "of 2.0 GiB sent", `PATCH /v1/sandboxes/11111111-1111-4111-8111-111111111111/network {"upload_limit_mb":2048}`},
		{[]string{"session", "network", "update", "11111111-1111-4111-8111-111111111111", "--upload-limit", "none"}, "", `PATCH /v1/sandboxes/11111111-1111-4111-8111-111111111111/network {"upload_limit_mb":0}`},
		{[]string{"network", "policy", "set", "ci", "--upload-limit", "500mb"}, "each sends at most 500.0 MiB", `PUT /v1/sandbox-network-policies/ci {"upload_limit_mb":500}`},
		{[]string{"network", "alerts", "get"}, "refused 50 connections within 10 minutes", "GET /v1/sandbox-network-alerts"},
		{[]string{"network", "alerts", "set", "--refusals", "50"}, "refused 50", `PUT /v1/sandbox-network-alerts {"refusals":50}`},
		{[]string{"network", "alerts", "disable"}, "", `PUT /v1/sandbox-network-alerts {"refusals":0}`},
	} {
		before := len(sent)
		if code, out := run(tc.args...); code != 0 || !strings.Contains(out, tc.out) || !slices.Equal(sent[before:], []string{tc.want}) {
			t.Errorf("%v: exit %d, sent %q, want %q\n%s", tc.args, code, sent[before:], tc.want, out)
		}
	}
	before := len(sent)
	for _, args := range [][]string{{"network", "alerts"}, {"network", "alerts", "set"}, {"network", "alerts", "set", "--refusals", "1001"}, {"network", "alerts", "get", "x"},
		{"session", "network", "update", "11111111-1111-4111-8111-111111111111", "--upload-limit", "500"}, {"session", "network", "update", "11111111-1111-4111-8111-111111111111", "--upload-limit", "0MB"},
		{"network", "policy", "set", "ci", "--upload-limit", "99999999GB"}, {"session", "create", "--upload-limit", "lots"}} {
		_, restoreErr := main.CaptureStderr(t)
		code, _ := run(args...)
		restoreErr()
		if code == 0 {
			t.Errorf("%v: accepted", args)
		}
	}
	if len(sent) != before {
		t.Fatalf("a refused command sent %q", sent[before:])
	}
}
