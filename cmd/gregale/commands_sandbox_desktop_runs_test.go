package main_test

// adr: 20261215080439 amendment 7 — `gregale sandbox desktop run` without a
// session has the run open its own desktop, waits on the session the run
// names and prints the answer; the flags that shape a desktop are refused
// with a session.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeDesktopRunsAPI struct {
	opened    []api.SandboxDesktopOneCallRunRequest
	onSession []api.SandboxDesktopRunRequest
	// reached is what the model said of the goal; a missed goal has a reason.
	reached *bool
}

func (f *fakeDesktopRunsAPI) serve(t *testing.T) {
	t.Helper()
	answer := "42 open leads."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		run := api.SandboxDesktopRun{ID: "run-1", SandboxID: "sbx-1", State: api.SandboxDesktopRunQueued, Model: "m", MaxSteps: 40}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/desktop-runs":
			var req api.SandboxDesktopOneCallRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.opened = append(f.opened, req)
		case "POST /v1/sandboxes/sbx-1/runs":
			var req api.SandboxDesktopRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.onSession = append(f.onSession, req)
		case "GET /v1/sandboxes/sbx-1/runs/run-1":
			run.State, run.Answer, run.Steps = api.SandboxDesktopRunSucceeded, &answer, 3
			if run.GoalReached = f.reached; f.reached != nil && !*f.reached {
				run.GoalProblem = "the site asks for a login"
			}
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(run)
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func desktopRunArgs(more ...string) []string {
	return append([]string{"sandbox-desktop", "run", "--goal", "Count the open leads", "--integration", testBrowserRunIntegration, "--model", "m"}, more...)
}

func TestSandboxDesktopRunOpensItsDesktop(t *testing.T) {
	f := &fakeDesktopRunsAPI{}
	f.serve(t)
	t.Setenv("CRM_PASSWORD", "hunter2")
	stdout, restore := main.CaptureStdout(t)
	code := main.Run(desktopRunArgs("--resolution", "1280x800", "--profile", "work", "--record", "--label", "team=ops", "--lifetime", "90s",
		"--type-credential-value", "crm=CRM_PASSWORD@crm.example.com"))
	restore()
	if code != 0 || !strings.Contains(stdout.String(), "42 open leads.") || len(f.opened) != 1 || len(f.onSession) != 0 {
		t.Fatalf("exit %d, opened %d, on a session %d: %s", code, len(f.opened), len(f.onSession), stdout)
	}
	req := f.opened[0]
	if req.Goal != "Count the open leads" || req.Resolution != "1280x800" || !req.Record || req.LifetimeS != 90 || req.Labels["team"] != "ops" ||
		req.DesktopProfile == nil || req.DesktopProfile.Name != "work" || req.Network == nil || req.Network.Mode != api.SandboxNetworkWeb ||
		len(req.Credentials) != 1 || !req.Credentials[0].Typed() {
		t.Errorf("sent %+v", req)
	}
}

func TestSandboxDesktopRunOnASession(t *testing.T) {
	f := &fakeDesktopRunsAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run(desktopRunArgs("sbx-1", "--no-wait"))
	restore()
	if code != 0 || len(f.onSession) != 1 || len(f.opened) != 0 || !strings.Contains(stdout.String(), "queued") {
		t.Fatalf("exit %d, opened %d, on a session %d: %s", code, len(f.opened), len(f.onSession), stdout)
	}
	for name, args := range map[string][]string{
		"a screen for a session":   desktopRunArgs("sbx-1", "--resolution", "1280x800"),
		"a recording of a session": desktopRunArgs("sbx-1", "--record"),
		"a mode without a profile": desktopRunArgs("--profile-mode", "read_only"),
		"two sessions":             desktopRunArgs("sbx-1", "sbx-2"),
		"an empty session":         desktopRunArgs(""),
		"no goal":                  {"sandbox-desktop", "run", "--integration", testBrowserRunIntegration, "--model", "m"},
		"a lifetime in the past":   desktopRunArgs("--lifetime", "-5s"),
	} {
		if code := main.Run(args); code == 0 {
			t.Errorf("%s: exit 0", name)
		}
	}
	if len(f.onSession)+len(f.opened) != 1 {
		t.Errorf("a refused run was sent: %d, %d", len(f.onSession), len(f.opened))
	}
}

// adr: 20261215080439 amendment 12 — a run that did not reach its goal prints
// its answer and exits 1.
func TestSandboxDesktopRunGoalNotReached(t *testing.T) {
	yes, no := true, false
	for name, tc := range map[string]struct {
		reached *bool
		code    int
		more    []string
	}{
		"reached":             {&yes, 0, nil},
		"not said":            {nil, 0, nil},
		"not reached":         {&no, 1, nil},
		"reached, as JSON":    {&yes, 0, []string{"--json"}},
		"not reached as JSON": {&no, 1, []string{"--json"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDesktopRunsAPI{reached: tc.reached}
			f.serve(t)
			stdout, restoreOut := main.CaptureStdout(t)
			stderr, restoreErr := main.CaptureStderr(t)
			code := main.Run(append(tc.more, desktopRunArgs()...))
			restoreErr()
			restoreOut()
			if code != tc.code || !strings.Contains(stdout.String(), "42 open leads.") {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, stdout)
			}
			said := strings.Contains(stderr.String(), "The goal was not reached: the site asks for a login")
			if len(tc.more) > 0 {
				said = strings.Contains(stdout.String(), "the site asks for a login")
			}
			if said != (tc.code == 1) {
				t.Errorf("says the goal was missed: %t\n%s\n%s", said, stdout, stderr)
			}
		})
	}
}
