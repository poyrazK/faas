package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIShowsPhaseBeforeLogsAndRetainsTimeline(t *testing.T) {
	const id = "9a660243-fe3f-4a5a-b31d-edb0eb111c99"
	const jobPath = "/v1/sandbox-jobs/" + id
	const guestLog = "command output\n"
	started := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	commandFinished := started.Add(2 * time.Second)
	reportFailed := commandFinished.Add(time.Second)
	exitCode := 0
	job := api.SandboxJob{
		ID: id, State: api.SandboxJobFailed, ExitCode: &exitCode, Problem: api.ErrValidation("the report directory does not exist"),
		Timeline: []api.SandboxJobPhase{
			{Name: api.SandboxJobPhaseCommand, StartedAt: started, FinishedAt: &commandFinished, Outcome: api.SandboxJobSucceeded},
			{Name: api.SandboxJobPhaseSavingReport, StartedAt: commandFinished, FinishedAt: &reportFailed, Outcome: api.SandboxJobFailed},
		},
	}
	var pages atomic.Int32
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == jobPath:
			if pages.Load() == 0 {
				_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: id, State: api.SandboxJobQueued, Phase: api.SandboxJobPhaseProvisioning})
			} else {
				_ = json.NewEncoder(w).Encode(job)
			}
		case r.Method == http.MethodGet && r.URL.Path == jobPath+"/logs":
			var page api.SandboxJobLogs
			switch pages.Add(1) {
			case 1:
				page.Phase = api.SandboxJobPhaseProvisioning
			case 2:
				page.Phase = api.SandboxJobPhaseCommand
				page.Stderr, page.StderrOffset = []byte(guestLog), int64(len(guestLog))
			default:
				page.Done = true
			}
			_ = json.NewEncoder(w).Encode(page)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if code := main.Run([]string{"sandbox", "job", "wait", id}); code != 1 {
		t.Fatalf("wait exited %d, output %s %s", code, stdout, stderr)
	}
	output := stderr.String()
	provisioning := strings.Index(output, "Provisioning sandbox\n")
	command := strings.Index(output, "Running command\n")
	guest := strings.Index(output, guestLog)
	if provisioning < 0 || command <= provisioning || guest <= command || strings.Count(output, "Provisioning sandbox\n") != 1 {
		t.Fatalf("phase changes and logs out of order: %s", output)
	}
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"sandbox", "job", "get", id}); code != 0 ||
		!strings.Contains(stdout.String(), "Exit code 0") ||
		!strings.Contains(stdout.String(), "Running command  succeeded  2s") ||
		!strings.Contains(stdout.String(), "Saving report  failed  1s") {
		t.Fatalf("reopened job exited %d, output %s %s", code, stdout, stderr)
	}
}
