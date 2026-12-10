package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPReturnsRetainedFailureDiagnosis(t *testing.T) {
	const sourceID = "a11f0dba-c704-4774-bba9-82f366d0af01"
	const vmID = "a11f0dba-c704-4774-bba9-82f366d0af02"
	const commandID = "a11f0dba-c704-4774-bba9-82f366d0af03"
	exitCode := 7
	jobs := map[string]api.SandboxJob{
		sourceID: {ID: sourceID, State: api.SandboxJobFailed, Failure: &api.SandboxJobFailure{
			Phase: api.SandboxJobPhaseProvisioning, Code: api.CodeSandboxWorkspaceUnavailable,
			Message: "The sandbox could not restore its source snapshot.", NextAction: "Upload the source again and submit a new job.",
		}},
		vmID: {ID: vmID, State: api.SandboxJobFailed, Outcome: &api.SandboxJobOutcome{
			Category: api.SandboxJobOutcomeInfrastructure, CommandStatus: api.SandboxJobCommandNotStarted,
			RetryDisposition: api.SandboxJobRetryIfSourceRetained,
		}, Failure: &api.SandboxJobFailure{
			Phase: api.SandboxJobPhaseProvisioning, Code: api.SandboxJobFailureVMLost,
			Message: "The sandbox VM became unavailable before the command started.", NextAction: "Rerun this job while its source is retained.",
		}},
		commandID: {ID: commandID, State: api.SandboxJobFailed, ExitCode: &exitCode, Failure: &api.SandboxJobFailure{
			Phase: api.SandboxJobPhaseCommand, Code: api.SandboxJobFailureCommandExit,
			Message: "The command exited with a nonzero status.", NextAction: "Review the job logs before retrying the command.",
		}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		job, ok := jobs[r.PathValue("id")]
		if r.Header.Get("Authorization") != "Bearer "+testToken || !ok {
			t.Errorf("unexpected sandbox job request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(job)
	})
	backend := httptest.NewServer(mux)
	defer backend.Close()
	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetSandbox},
	}, api.MCPProtocolVersion)
	for _, id := range []string{sourceID, vmID, commandID} {
		for _, tool := range []string{"gregale_get_sandbox_job", "gregale_wait_sandbox_job"} {
			result := callTool(t, ctx, cs, tool, map[string]any{"job_id": id}, false)
			var got api.SandboxJobFailure
			if err := json.Unmarshal(result["failure"], &got); err != nil || got != *jobs[id].Failure ||
				stringField(t, result, "state") != api.SandboxJobFailed || tool == "gregale_wait_sandbox_job" && string(result["done"]) != "true" {
				t.Fatalf("%s returned %s", tool, result)
			}
			if want := jobs[id].Outcome; want != nil {
				var outcome api.SandboxJobOutcome
				if err := json.Unmarshal(result["outcome"], &outcome); err != nil || outcome != *want {
					t.Fatalf("%s lost the typed outcome: %s", tool, result)
				}
			} else if _, ok := result["outcome"]; ok {
				t.Fatalf("%s added an outcome to a legacy receipt: %s", tool, result)
			}
			if id == commandID && string(result["exit_code"]) != "7" {
				t.Fatalf("%s lost the command exit code: %s", tool, result)
			}
		}
	}
}
