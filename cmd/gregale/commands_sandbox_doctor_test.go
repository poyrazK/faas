package main_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxdoctor"
)

func TestSandboxSessionDoctorCLIReportsDeniedProvider(t *testing.T) {
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fp_command_fixture" || r.Method != http.MethodGet {
			t.Error("a policy denial should use control-plane reads only")
		}
		switch r.URL.Path {
		case commandSandbox:
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "ready", Token: "sandbox-fixture",
				Network: api.SandboxNetwork{Mode: "registries"}})
		case commandSandbox + "/egress":
			_ = json.NewEncoder(w).Encode(api.SandboxEgress{SandboxID: commandSandboxID, Mode: "registries"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	if code := main.Run([]string{"--json", "sandbox", "session", "doctor", commandSandboxID, "--probe", "anthropic"}); code != 1 {
		t.Fatalf("doctor exited %d: %s %s", code, stdout, stderr)
	}
	var r sandboxdoctor.Report
	if err := json.Unmarshal(stdout.Bytes(), &r); err != nil || r.Session.Availability != "ready" || r.Probe == nil || r.Probe.Status != "policy_denied" {
		t.Fatalf("doctor JSON = %s (%v)", stdout, err)
	}
}
