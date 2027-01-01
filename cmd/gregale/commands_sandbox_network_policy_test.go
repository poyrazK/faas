package main_test

// adr: 20261230143000 — `gregale sandbox network policy` lists, reads, saves
// and deletes named network policies, and a session is created on one or moved
// to one with --policy; bad input is refused before any request.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxNetworkPolicyCommands(t *testing.T) {
	var sent []string
	const view = `{"name":"ci","allow":["github.com"],"deny":[],"enforcement":"enforce","revision":3,"sandboxes":{"active":4,"pending":2}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/sandbox-network-policies":
			_, _ = io.WriteString(w, `{"items":[`+view+`]}`)
		case r.Method == http.MethodPatch:
			_, _ = io.WriteString(w, `{"sandbox_id":"s1","revision":2,"applied":"live","network":{"mode":"web","policy":"ci","allow":["github.com"]},"credentials":[]}`)
		default:
			_, _ = io.WriteString(w, view)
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
	if code, out := run("network", "policy", "list"); code != 0 || !strings.Contains(out, "used by 4 sandboxes, 2 still to take these rules") {
		t.Fatalf("list: exit %d\n%s", code, out)
	}
	if code, out := run("network", "policy", "get", "ci"); code != 0 || !strings.Contains(out, "ci (revision 3)") {
		t.Fatalf("get: exit %d\n%s", code, out)
	}
	if code, _ := run("network", "policy", "set", "ci", "--allow", "github.com", "--deny", "gist.github.com", "--report-only"); code != 0 {
		t.Fatalf("set: exit %d", code)
	}
	if code, _ := run("network", "policy", "rm", "ci"); code != 0 {
		t.Fatalf("rm: exit %d", code)
	}
	if code, out := run("session", "network", "update", "s1", "--policy", "ci"); code != 0 || !strings.Contains(out, "policy ci") {
		t.Fatalf("session network update: exit %d\n%s", code, out)
	}
	want := []string{
		"GET /v1/sandbox-network-policies",
		"GET /v1/sandbox-network-policies/ci",
		`PUT /v1/sandbox-network-policies/ci {"allow":["github.com"],"deny":["gist.github.com"],"enforcement":"report"}`,
		"DELETE /v1/sandbox-network-policies/ci",
		`PATCH /v1/sandboxes/s1/network {"network":{"mode":"","policy":"ci"}}`,
	}
	if !slices.Equal(sent, want) {
		t.Fatalf("sent\n%s\nwant\n%s", strings.Join(sent, "\n"), strings.Join(want, "\n"))
	}
	for _, args := range [][]string{{}, {"bogus"}, {"list", "x"}, {"get"}, {"rm"}, {"set", "ci"}, {"set", "none", "--allow", "a.com"}, {"set", "ci", "--deny", "a.com:22"}} {
		_, restoreErr := main.CaptureStderr(t)
		code, _ := run(append([]string{"network", "policy"}, args...)...)
		restoreErr()
		if code == 0 {
			t.Errorf("%v: accepted", args)
		}
	}
	if len(sent) != len(want) {
		t.Fatalf("a refused command sent %q", sent[len(want):])
	}
}
