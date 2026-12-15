package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIShowsRetainedFailureDiagnosis(t *testing.T) {
	const id = "9a660243-fe3f-4a5a-b31d-edb0eb111c99"
	const jobPath = "/v1/sandbox-jobs/" + id
	exitCode := 7
	for _, tc := range []struct {
		name, phase, label, code, message, action string
		commandExit                               *int
		waitExit                                  int
	}{
		{"expired source", api.SandboxJobPhaseProvisioning, "Provisioning sandbox", api.CodeSandboxWorkspaceUnavailable,
			"The sandbox could not restore its source snapshot.", "Upload the source again and submit a new job.", nil, 1},
		{"VM lost", api.SandboxJobPhaseProvisioning, "Provisioning sandbox", api.SandboxJobFailureVMLost,
			"The sandbox VM became unavailable before the command started.", "Rerun this job while its source is retained.", nil, 1},
		{"command failed", api.SandboxJobPhaseCommand, "Running command", api.SandboxJobFailureCommandExit,
			"The command exited with a nonzero status.", "Review the job logs before retrying the command.", &exitCode, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := api.SandboxJob{ID: id, State: api.SandboxJobFailed, ExitCode: tc.commandExit,
				Failure: &api.SandboxJobFailure{Phase: tc.phase, Code: tc.code, Message: tc.message, NextAction: tc.action}}
			stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
				checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case jobPath:
					_ = json.NewEncoder(w).Encode(job)
				case jobPath + "/logs":
					_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Done: true})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			})
			for _, invocation := range []struct {
				action string
				exit   int
			}{{"get", 0}, {"wait", tc.waitExit}} {
				stdout.Reset()
				stderr.Reset()
				code := main.Run([]string{"sandbox", "job", invocation.action, id})
				output := stderr.String()
				if code != invocation.exit || !strings.Contains(output, tc.label+" ("+tc.code+")") ||
					!strings.Contains(output, tc.message) || !strings.Contains(output, tc.action) {
					t.Fatalf("%s exited %d, output %s %s", invocation.action, code, stdout, stderr)
				}
			}
			stdout.Reset()
			stderr.Reset()
			var receipt api.SandboxJob
			if code := main.Run([]string{"--json", "sandbox", "job", "get", id}); code != 0 ||
				json.Unmarshal(stdout.Bytes(), &receipt) != nil || receipt.Failure == nil || *receipt.Failure != *job.Failure {
				t.Fatalf("JSON get exited %d, output %s %s", code, stdout, stderr)
			}
		})
	}
}
