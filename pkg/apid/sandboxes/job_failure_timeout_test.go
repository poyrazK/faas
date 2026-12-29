package sandboxes

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A job whose command the guest stopped at timeout_seconds read "The command
// stopped on signal 15." with the code sandbox_job_command_signaled. It says
// that the time ran out, on the job and on the step.
func TestSandboxJobFailureNamesATimeout(t *testing.T) {
	started := time.Unix(1800000000, 0).UTC()
	job := &agentstore.SandboxJob{Progress: agentstore.SandboxJobProgress{
		Signal: 15, TimedOut: true,
		Steps: []api.SandboxJobStepResult{{Name: "test", StartedAt: &started, State: api.SandboxJobStarting}},
	}}
	finishJobStep(job, api.SandboxJobFailed, started.Add(10*time.Second))
	if step := job.Progress.Steps[0]; !step.TimedOut || step.Signal != 15 {
		t.Fatalf("step = %+v, want it to record the timeout", step)
	}
	failure := sandboxJobFailure(job, nil)
	if failure.Code != api.SandboxJobFailureTimeBudget || failure.Phase != api.SandboxJobPhaseCommand ||
		failure.Message != "The command ran out of the job's time (timeout_seconds) and was stopped." {
		t.Fatalf("failure = %+v", failure)
	}

	job.Progress.TimedOut = false
	if failure := sandboxJobFailure(job, nil); failure.Code != api.SandboxJobFailureCommandSignaled || failure.Message != "The command stopped on signal 15." {
		t.Fatalf("a signal without a timeout = %+v", failure)
	}
}
