package main_test

// adr: 20261224140700 §2 — `gregale sandbox preview policy get|set|clear`
// reads and replaces the account's IP allowlist of sandbox ports; clear sends
// an empty list, and a bad range is refused before any request.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// servePreviewPolicy fakes the policy routes and returns the bodies put.
func servePreviewPolicy(t *testing.T) *[]string {
	t.Helper()
	puts, current := &[]string{}, `{"allowed_ips":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sandbox-preview-policy" || (r.Method != http.MethodGet && r.Method != http.MethodPut) {
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			current = strings.TrimSpace(string(body))
			*puts = append(*puts, current)
		}
		_, _ = io.WriteString(w, current)
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return puts
}

func TestSandboxPreviewPolicyCommands(t *testing.T) {
	puts := servePreviewPolicy(t)
	run := func(args ...string) (int, string) {
		out, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox", "preview", "policy"}, args...))
		restore()
		return code, out.String()
	}
	if code, out := run("get"); code != 0 || !strings.Contains(out, "No account IP allowlist") {
		t.Fatalf("get empty: exit %d\n%s", code, out)
	}
	if code, out := run("set", "--allow-ip", "203.0.113.0/24", "--allow-ip", "2001:db8::/32"); code != 0 || !strings.Contains(out, "allow 203.0.113.0/24, 2001:db8::/32") {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	if code, out := run("clear"); code != 0 || !strings.Contains(out, "No account IP allowlist") {
		t.Fatalf("clear: exit %d\n%s", code, out)
	}
	want := []string{`{"allowed_ips":["203.0.113.0/24","2001:db8::/32"]}`, `{"allowed_ips":[]}`}
	if !slices.Equal(*puts, want) {
		t.Fatalf("sent %q, want %q", *puts, want)
	}
	for _, args := range [][]string{{"set"}, {"set", "--allow-ip", "office"}, {"set", "--allow-ip", "0.0.0.0/0"}, {"get", "extra"}, {"clear", "extra"}, {"bogus"}, {}} {
		_, restoreErr := main.CaptureStderr(t)
		code, _ := run(args...)
		restoreErr()
		if code == 0 {
			t.Errorf("%v: accepted", args)
		}
	}
	if len(*puts) != 2 {
		t.Fatalf("a refused command sent %q", *puts)
	}
}

func TestSandboxPreviewPolicyJSON(t *testing.T) {
	servePreviewPolicy(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-preview-policy", "set", "--allow-ip", "203.0.113.7", "--json"})
	restore()
	var got api.SandboxPreviewPolicy
	if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil || !slices.Equal(got.AllowedIPs, []string{"203.0.113.7"}) {
		t.Fatalf("json: exit %d\n%s", code, out)
	}
}
