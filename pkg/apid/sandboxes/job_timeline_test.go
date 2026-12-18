package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobTimelineSeparatesCommandAndReportOutcomes(t *testing.T) {
	f := newFixture(t)
	sb, status := f.create(t, pro(), `{"preset":"codex"}`)
	if status != http.StatusCreated {
		t.Fatalf("create sandbox = %d", status)
	}
	const source = "bb5bbd38-0249-4cc0-aa76-2cf9a6140a88"
	const handle = "c0000000000000001"
	jobPath := "/v1/sandbox-jobs/" + jobID
	guestPath := "/v1/sandboxes/" + sb.ID
	created := f.now
	jobs := &sandboxJobFixtureStore{sessions: f.store, job: agentstore.SandboxJob{
		ID: jobID, AccountID: account, SandboxID: sb.ID, State: api.SandboxJobQueued, CreatedAt: created,
		Request: agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			SnapshotID: source, Command: []string{"true"}, Artifact: "report",
		}},
	}}
	f.h.Jobs = jobs
	f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }

	resultProblem := api.ErrValidation("the report directory does not exist")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", func(w http.ResponseWriter, r *http.Request) { f.h.GetJob(w, r, pro()) })
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/logs", func(w http.ResponseWriter, r *http.Request) { f.h.JobLogs(w, r, pro()) })
	mux.HandleFunc("POST "+guestPath+"/exec", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: handle})
	})
	mux.HandleFunc("GET "+guestPath+"/exec/"+handle, func(w http.ResponseWriter, r *http.Request) {
		exitCode := 0
		out := sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: handle, ExitCode: &exitCode}}
		if r.URL.Query().Get("stdout_offset") == "0" {
			out.Stdout = []byte(strings.Repeat("x", api.SandboxMCPStreamMaxBytes))
			out.Stderr = []byte("note")
			out.StdoutOffset, out.StderrOffset = api.SandboxMCPStreamMaxBytes, 4
		} else {
			if r.URL.Query().Get("stdout_offset") != strconv.Itoa(api.SandboxMCPStreamMaxBytes) || r.URL.Query().Get("stderr_offset") != "4" {
				t.Errorf("log cursors = %v", r.URL.Query())
			}
			out.Stdout = []byte("tail")
			out.StdoutOffset, out.StderrOffset = api.SandboxMCPStreamMaxBytes+4, 4
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST "+guestPath+"/workspace:persist", func(w http.ResponseWriter, r *http.Request) {
		checkpoint, err := jobs.SandboxJob(r.Context(), account, jobID)
		if err != nil || checkpoint.View().Phase != api.SandboxJobPhaseSavingReport ||
			checkpoint.State != api.SandboxJobSavingArchive || checkpoint.Progress.ExitCode == nil || *checkpoint.Progress.ExitCode != 0 {
			t.Errorf("report save checkpoint = %+v, %v", checkpoint, err)
		}
		api.WriteProblem(w, resultProblem)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	f.h.JobClient = api.NewClient(server.URL, "").SetCompletionCache(nil)
	reader := api.NewClient(server.URL, "local-test-token").SetCompletionCache(nil)

	step := func() {
		t.Helper()
		f.now = f.now.Add(time.Second)
		if err := f.h.ProcessJob(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	step() // Provisioning, with no command output.
	logs, err := reader.ReadSandboxJobLogs(t.Context(), jobID, 0, 0)
	if err != nil || logs.Phase != api.SandboxJobPhaseProvisioning || logs.Done || len(logs.Stdout)+len(logs.Stderr) != 0 {
		t.Fatalf("quiet log page = %+v, %v", logs, err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	step() // Source snapshot is already restored in the ready VM.
	step() // Dispatch the command.
	step() // A full stdout page and a short stderr page.
	step() // Drain the remaining stdout and observe exit 0.
	step() // Observe the report failure.
	step() // Request teardown.
	f.store.sessions[0].State = agentstore.SandboxClosed
	step() // Observe teardown.

	tail, err := reader.ReadSandboxJobLogs(t.Context(), jobID, api.SandboxMCPStreamMaxBytes, 0)
	if err != nil || string(tail.Stdout) != "tail" || string(tail.Stderr) != "note" || tail.Truncated || !tail.Done {
		t.Fatalf("final log page = %+v, %v", tail, err)
	}
	reopened, err := reader.GetSandboxJob(t.Context(), jobID)
	if err != nil || reopened.State != api.SandboxJobFailed || reopened.Phase != "" || reopened.ExitCode == nil ||
		*reopened.ExitCode != 0 || reopened.Archive != nil || reopened.Problem == nil || reopened.Problem.Detail != resultProblem.Detail ||
		reopened.Failure == nil || reopened.Failure.Phase != api.SandboxJobPhaseSavingReport ||
		reopened.Failure.Code != resultProblem.Code || reopened.Failure.NextAction == "" {
		t.Fatalf("reconnected to %s: %+v, %v", jobPath, reopened, err)
	}
	want := []struct {
		phase, outcome string
		duration       time.Duration
	}{
		{api.SandboxJobPhaseProvisioning, api.SandboxJobSucceeded, 2 * time.Second},
		{api.SandboxJobPhaseCommand, api.SandboxJobSucceeded, 3 * time.Second},
		{api.SandboxJobPhaseSavingReport, api.SandboxJobFailed, time.Second},
		{api.SandboxJobPhaseCleanup, api.SandboxJobSucceeded, 2 * time.Second},
	}
	if len(reopened.Timeline) != len(want) {
		t.Fatalf("timeline = %+v", reopened.Timeline)
	}
	started := created
	for i, phase := range reopened.Timeline {
		expected := want[i]
		if phase.Name != expected.phase || phase.Outcome != expected.outcome || !phase.StartedAt.Equal(started) ||
			phase.FinishedAt == nil || phase.FinishedAt.Sub(phase.StartedAt) != expected.duration {
			t.Fatalf("phase %d = %+v, want %+v starting at %v", i, phase, expected, started)
		}
		started = *phase.FinishedAt
	}
}
