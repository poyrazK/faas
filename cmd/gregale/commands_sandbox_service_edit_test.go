package main_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxServiceEditCLI(t *testing.T) {
	var requests atomic.Int32
	paths := []string{"src", "config/app.yml"}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if sandboxCommandRoute(t, w, r, "edit-token") {
			return
		}
		if r.URL.Path != commandSandbox+"/services/api" {
			t.Error(r.URL)
		}
		item := api.SandboxService{Name: "api", Handle: commandHandle, State: "running", RestartOnEdit: paths, RestartPolicy: &api.SandboxServiceRestartPolicy{Mode: "on_edit", MaxRestarts: 2}}
		switch r.Method {
		case http.MethodPut:
			var req api.SandboxServiceStartRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !slices.Equal(req.RestartOnEdit, paths) || req.RestartPolicy == nil || req.RestartPolicy.Mode != "on_edit" || req.RestartPolicy.MaxRestarts != 2 || !slices.Equal(req.Command, []string{"python", "-m", "myapi"}) {
				t.Errorf("bad start %+v", req)
			}
		case http.MethodGet:
			const old = "c1111111111111111"
			item.RestartCount = 1
			item.RestartHistory = []api.SandboxServiceRun{{Handle: old, TerminationReason: "signal", Automatic: true, RestartedOnEdit: true}}
			item.EditRestartHistory = []api.SandboxServiceEditRestart{{Operation: "apply", Paths: []string{"src/a"}, State: "running", Handle: old, Replacement: commandHandle, AtUnix: 1234}}
		default:
			t.Error(r.Method)
		}
		_ = json.NewEncoder(w).Encode(item)
	})
	run := func(verb string, args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "service", verb, commandSandboxID, "api"}, args...))
	}
	if run("start", "--restart-on-edit", "../bad", "--", "dev") == 0 || run("start", "--restart", "never", "--restart-on-edit", "src", "--", "dev") == 0 || requests.Load() != 0 {
		t.Fatal("invalid paths or incompatible policy reached the service")
	}
	if run("start", "--restart-on-edit", "src", "--restart-on-edit", "config/app.yml", "--max-restarts", "2", "--", "python", "-m", "myapi") != 0 || !strings.Contains(stdout.String(), "restart_on_edit=src,config/app.yml") {
		t.Fatal(stdout, stderr)
	}
	if run("status") != 0 || !strings.Contains(stdout.String(), "trigger=edit") || !strings.Contains(stdout.String(), "paths=src/a replacement="+commandHandle) {
		t.Fatal(stdout, stderr)
	}
}
