package main_test

// adr: 20270101150000 §6 — `gregale sandbox package policy get|set|clear`
// reads and replaces the account's package rules, and the same flags give
// one session its own.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxPackagePolicyCommands(t *testing.T) {
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		var p api.SandboxPackagePolicy
		_ = json.Unmarshal(body, &p.SandboxPackages)
		p.Effective = p.SandboxPackages
		if p.Effective.Malware == "" {
			p.Effective.Malware = "report"
		}
		_ = json.NewEncoder(w).Encode(p)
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
		args      []string
		sent, out string
	}{
		{[]string{"package", "policy", "get"}, "GET /v1/sandbox-package-policy", "recorded, not blocked"},
		{[]string{"package", "policy", "set", "--malware", "block", "--min-package-age", "3", "--age-exempt-package", "npm:@acme/ui", "--deny-package", "pypi:example@1.2"},
			`PUT /v1/sandbox-package-policy {"malware":"block","min_age_days":3,"age_exempt":["npm:@acme/ui"],"deny":["pypi:example@1.2"]}`, "less than 3 days ago"},
		{[]string{"package", "policy", "clear"}, "PUT /v1/sandbox-package-policy {}", "saved"},
		{[]string{"session", "network", "update", "sb-1", "--min-package-age", "3"}, `PATCH /v1/sandboxes/sb-1/network {"packages":{"min_age_days":3}}`, ""},
	} {
		sent = nil
		if code, out := run(tc.args...); code != 0 || len(sent) != 1 || strings.TrimSpace(sent[0]) != tc.sent || !strings.Contains(out, tc.out) {
			t.Errorf("%v: exit %d, sent %q\n%s", tc.args, code, sent, out)
		}
	}
	sent = nil
	for _, args := range [][]string{{"package", "policy", "set"}, {"package", "policy", "get", "extra"}, {"package", "policy", "bogus"}} {
		_, restoreErr := main.CaptureStderr(t)
		code, _ := run(args...)
		restoreErr()
		if code == 0 || len(sent) != 0 {
			t.Errorf("%v: exit %d, sent %q", args, code, sent)
		}
	}
}
