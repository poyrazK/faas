//go:build unix

// adr: 20261128195037
package main_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `env exec` runs the command with the scope's values over the shell's own,
// sends the authenticator code, returns the child's exit code, and refuses
// production without asking the server (ADR-20261128195037 §3).
func TestEnvExec(t *testing.T) {
	var requests, codes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		codes = append(codes, r.Header.Get(api.EnvExecMFACodeHeader))
		main.WriteJSONTest(w, api.EnvExecResponse{App: "hello", Scope: "staging",
			Variables: map[string]string{"API_TOKEN": "tok", "LOG_LEVEL": "debug"}, SealedKeys: []string{"API_TOKEN"}})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("LOG_LEVEL", "local")
	t.Setenv("KEEP_ME", "kept")
	out := filepath.Join(t.TempDir(), "env.txt")

	exec := func(scope, script string) int {
		return main.Run([]string{"env", "exec", "--app", "hello", "--env", scope, "--mfa-code", "123456", "--", "/bin/sh", "-c", script})
	}
	if code := exec("staging", `printf '%s:%s:%s' "$API_TOKEN" "$LOG_LEVEL" "$KEEP_ME" > `+out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "tok:debug:kept" {
		t.Fatalf("child saw %q, want tok:debug:kept", got)
	}
	if len(requests) != 1 || requests[0] != "POST /v1/apps/hello/env/exec?scope=staging" || codes[0] != "123456" {
		t.Fatalf("requests %v codes %v", requests, codes)
	}
	if code := exec("staging", "exit 3"); code != 3 {
		t.Fatalf("exit %d, want the child's 3", code)
	}
	for _, scope := range []string{"production", "default"} {
		if code := exec(scope, "exit 0"); code == 0 {
			t.Fatalf("%s: exit 0, want a refusal", scope)
		}
	}
	if len(requests) != 2 {
		t.Fatalf("production reached the server: %v", requests)
	}
}
