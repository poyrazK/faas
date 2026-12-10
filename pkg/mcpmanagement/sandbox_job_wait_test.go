package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPWaitReturnsCurrentOrTerminalReceipt(t *testing.T) {
	const id = "1d47e9c0-36c4-4db5-88bb-5e3e6501d5fc"
	const tool = "gregale_wait_sandbox_job"
	exitCode := 0
	running := api.SandboxJob{ID: id, State: api.SandboxJobRunning, Phase: api.SandboxJobPhaseCommand}
	started := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	reportStarted := started.Add(2 * time.Second)
	reportFinished := reportStarted.Add(time.Second)
	failed := api.SandboxJob{ID: id, State: api.SandboxJobFailed, ExitCode: &exitCode,
		Timeline: []api.SandboxJobPhase{
			{Name: api.SandboxJobPhaseCommand, StartedAt: started, FinishedAt: &reportStarted, Outcome: api.SandboxJobSucceeded},
			{Name: api.SandboxJobPhaseSavingReport, StartedAt: reportStarted, FinishedAt: &reportFinished, Outcome: api.SandboxJobFailed},
		}}
	var finish atomic.Bool
	var finalReads atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sandbox-jobs/"+id ||
			r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("unexpected sandbox job wait request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		job := running
		if finish.Load() && finalReads.Add(1) > 1 {
			job = failed
		}
		_ = json.NewEncoder(w).Encode(job)
	}))
	defer backend.Close()

	cs, ctx := connectConfiguredTestServer(t, backend, Options{
		APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetSandbox},
	}, api.MCPProtocolVersion)
	pending := callTool(t, ctx, cs, tool, map[string]any{"job_id": id, "wait_seconds": 1}, false)
	if string(pending["done"]) != "false" || stringField(t, pending, "id") != id || stringField(t, pending, "state") != running.State ||
		stringField(t, pending, "phase") != api.SandboxJobPhaseCommand {
		t.Fatalf("wait budget returned %s", pending)
	}

	finish.Store(true)
	done := callTool(t, ctx, cs, tool, map[string]any{"job_id": id, "wait_seconds": 4}, false)
	var timeline []api.SandboxJobPhase
	if string(done["done"]) != "true" || stringField(t, done, "id") != id || stringField(t, done, "state") != failed.State ||
		string(done["exit_code"]) != "0" || json.Unmarshal(done["timeline"], &timeline) != nil || len(timeline) != 2 ||
		timeline[0].Name != api.SandboxJobPhaseCommand || timeline[0].Outcome != api.SandboxJobSucceeded ||
		timeline[1].Name != api.SandboxJobPhaseSavingReport || timeline[1].Outcome != api.SandboxJobFailed ||
		finalReads.Load() != 2 {
		t.Fatalf("terminal wait returned %s after %d reads", done, finalReads.Load())
	}
}
