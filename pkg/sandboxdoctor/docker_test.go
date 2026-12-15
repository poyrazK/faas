package sandboxdoctor_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxdoctor"
)

// adr: 20261207161113 §11 — doctor reports the daemon state and the end of
// dockerd.log for a session that asked for Docker.
func TestSandboxDoctorReportsDocker(t *testing.T) {
	const id = "5d0a7bc1-3f5e-4b8e-9d8a-2a7d4f0c1e11"
	const base = "/v1/sandboxes/" + id
	longLog := make([]string, 30)
	for i := range longLog {
		longLog[i] = fmt.Sprintf("level=info msg=line-%d", i)
	}
	for _, tc := range []struct {
		name, state     string
		docker          bool
		outcome         *api.SandboxOutcome
		result          api.SandboxForegroundExecResult
		wantExec        bool
		wantStatus      string
		wantVersion     string
		wantReady       bool
		wantLog         []string
		wantNoDockerKey bool
	}{
		{name: "no docker asked", state: "ready", wantReady: true, wantNoDockerKey: true},
		{name: "running", state: "ready", docker: true, wantExec: true, wantReady: true, wantStatus: "running", wantVersion: "28.5.1",
			result:  api.SandboxForegroundExecResult{Stdout: "28.5.1\nlevel=info msg=\"API listen on /var/run/docker.sock\"\n"},
			wantLog: []string{`level=info msg="API listen on /var/run/docker.sock"`}},
		{name: "stopped keeps the last 20 log lines", state: "ready", docker: true, wantExec: true, wantStatus: "stopped",
			result:  api.SandboxForegroundExecResult{Stdout: "\n" + strings.Join(longLog, "\n") + "\n"},
			wantLog: longLog[10:]},
		{name: "control characters are dropped", state: "ready", docker: true, wantExec: true, wantStatus: "stopped",
			result:  api.SandboxForegroundExecResult{Stdout: "\n\x1b[31mfailed\x1b[0m to start\n\x07\n"},
			wantLog: []string{"[31mfailed[0m to start"}},
		{name: "hung daemon", state: "ready", docker: true, wantExec: true, wantStatus: "stopped",
			result: api.SandboxForegroundExecResult{TimedOut: true, ExitCode: 137}},
		{name: "check failed", state: "ready", docker: true, wantExec: true, wantStatus: "not_tested", wantReady: true,
			result: api.SandboxForegroundExecResult{ExitCode: 127}},
		{name: "paused session is not touched", state: "paused", docker: true, wantStatus: "not_tested"},
		{name: "failed start names the reason", state: "failed", docker: true, wantStatus: "unavailable",
			outcome: &api.SandboxOutcome{Code: api.CodeSandboxDockerUnavailable, Message: "no dockerd on PATH"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == base:
					_ = json.NewEncoder(w).Encode(api.Sandbox{ID: id, State: tc.state, Token: "session-credential",
						ExpiresAt: time.Now().Add(time.Hour), Docker: tc.docker, Outcome: tc.outcome,
						Network: api.SandboxNetwork{Mode: "registries"}})
				case r.Method == http.MethodGet && r.URL.Path == base+"/egress":
					_ = json.NewEncoder(w).Encode(api.SandboxEgress{SandboxID: id, Mode: "registries"})
				case r.Method == http.MethodPost && r.URL.Path == base+"/exec":
					calls.Add(1)
					var req struct {
						Command []string `json:"cmd"`
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Command) != 6 ||
						req.Command[4] != "/var/log/gregale/dockerd.log" || req.Command[5] != "20" {
						t.Errorf("unexpected Docker check %v: %v", req.Command, err)
					}
					_ = json.NewEncoder(w).Encode(tc.result)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			report, err := sandboxdoctor.Inspect(t.Context(), api.NewClient(server.URL, "account-credential"), id, "")
			if err != nil {
				t.Fatal(err)
			}
			if (calls.Load() == 1) != tc.wantExec || calls.Load() > 1 || report.Ready() != tc.wantReady {
				t.Fatalf("exec calls %d, ready %v", calls.Load(), report.Ready())
			}
			if tc.wantNoDockerKey {
				if report.Docker != nil {
					t.Fatalf("doctor reported Docker for a session without it: %+v", report.Docker)
				}
				return
			}
			d := report.Docker
			if d == nil || d.Status != tc.wantStatus || d.Version != tc.wantVersion || d.Summary == "" {
				t.Fatalf("docker %+v, want status %s version %q", d, tc.wantStatus, tc.wantVersion)
			}
			if strings.Join(d.LogTail, "|") != strings.Join(tc.wantLog, "|") {
				t.Fatalf("log tail %q, want %q", d.LogTail, tc.wantLog)
			}
			if tc.outcome != nil && !strings.Contains(d.Summary, tc.outcome.Message) {
				t.Fatalf("summary %q does not name the reason", d.Summary)
			}
			if raw, _ := json.Marshal(report); strings.Contains(string(raw), "session-credential") {
				t.Fatal("report exposed the session token")
			}
		})
	}
}
