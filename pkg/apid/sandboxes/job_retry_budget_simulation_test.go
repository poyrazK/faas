package sandboxes_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobRetryBudgetSimulation(t *testing.T) {
	f, s, _ := newRetryFixture(t)
	two := 2
	// 27.5s are available at the scheduled retry time, 26.5s at dispatch.
	run := retryRun("recovered", 7, 0)
	history := run.Progress.Steps[0].AttemptHistory
	history[0].TimeoutMS, history[1].TimeoutMS = 30000, 26500
	s.runs = []agentstore.SandboxJobReliabilityRun{run}
	for _, tc := range []struct {
		name             string
		minimum, reserve int
		outcome, reason  string
		avoided, capped  int
		backoff          int64
		late             bool
	}{
		{"early", 28, 0, "lost_recovery", "retry_min_runtime", 1, 0, 2000, false},
		{"late", 27, 0, "lost_recovery", "retry_min_runtime", 1, 0, 0, true},
		{"fits", 26, 0, "unchanged", "", 0, 0, 0, false},
		{"combined", 22, 5, "lost_recovery", "retry_min_runtime", 1, 0, 0, true},
		{"reduced limit", 0, 5, "unchanged", "", 0, 1, 0, false},
		{"ambiguous exit", 0, 26, "inconclusive", "retry_timeout_changed", 0, 1, 0, false},
		{"late reserve", 0, 27, "lost_recovery", "retry_reserve", 1, 0, 0, true},
		{"early reserve", 0, 28, "lost_recovery", "retry_reserve", 1, 0, 2000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &two, RetryBackoffSeconds: 2,
				RetryMinRuntimeSeconds: tc.minimum, RetryReserveSeconds: tc.reserve}
			got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req)
			if err != nil || len(got.Jobs) != 1 {
				t.Fatalf("simulation %+v %v", got, err)
			}
			job := got.Jobs[0]
			if job.Outcome != tc.outcome || job.Reason != tc.reason || job.SkippedAtDispatch != tc.late ||
				got.AvoidedRetries != tc.avoided || got.LostRecoveries != tc.avoided || got.SavedComputeMBSeconds != float64(512*tc.avoided) ||
				got.SavedBackoffMS != tc.backoff || job.CappedRetries != tc.capped || got.CappedRetries != tc.capped || len(f.store.sessions) != 0 {
				t.Fatalf("unexpected simulation %+v", got)
			}
		})
	}
	history[1].TimeoutMS = 0
	req := api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &two, RetryBackoffSeconds: 2, RetryReserveSeconds: 5}
	if got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req); err != nil || got.Inconclusive != 1 || got.Jobs[0].Reason != "missing_retry_timeout" {
		t.Fatalf("expected missing timeout %+v %v", got, err)
	}
}

func TestSandboxJobRetryBudgetSimulationLiftsReserve(t *testing.T) {
	f, s, spec := newRetryFixture(t)
	spec.Steps[0].RetryReserveSeconds = 26
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	run := retryRun("recovered", 7, 0)
	run.Progress.Steps[0].AttemptHistory[1].TimeoutMS = 500
	s.runs = []agentstore.SandboxJobReliabilityRun{run}
	two := 2
	req := api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &two, RetryBackoffSeconds: 2}
	got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req)
	if err != nil || got.Inconclusive != 1 || got.CappedRetries != 0 || got.Jobs[0].Reason != "retry_timeout_changed" {
		t.Fatalf("unobserved result after lifting reserve %+v %v", got, err)
	}
}

func TestSandboxJobRetryBudgetReplaySkippedDispatch(t *testing.T) {
	f, s, spec := newRetryFixture(t)
	spec.Steps[0].RetryMinRuntimeSeconds = 27
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	run := retryRun("skipped", 7, 0)
	step := &run.Progress.Steps[0]
	a := &step.AttemptHistory[0]
	a.RetrySkippedAt = &step.AttemptHistory[1].StartedAt
	a.RetryReason = "retry_min_runtime"
	step.Attempts, step.State, step.ExitCode, step.FinishedAt = 1, a.State, a.ExitCode, a.FinishedAt
	step.AttemptHistory = step.AttemptHistory[:1]
	run.State = step.State
	s.runs = []agentstore.SandboxJobReliabilityRun{run}
	two := 2
	req := api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &two, RetryBackoffSeconds: 2, RetryMinRuntimeSeconds: 27}
	if got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req); err != nil || got.Unchanged != 1 || got.AvoidedRetries != 0 {
		t.Fatalf("expected same skip %+v %v", got, err)
	}
	req.RetryMinRuntimeSeconds = 0
	if got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req); err != nil || got.Inconclusive != 1 || got.Jobs[0].Reason != "additional_retry" {
		t.Fatalf("expected unknown result for extra retry %+v %v", got, err)
	}
	a.RetrySkippedAt = a.FinishedAt
	if got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req); err != nil || got.Inconclusive != 1 || got.Jobs[0].Reason != "interrupted_retry" {
		t.Fatalf("invalid skip chronology accepted %+v %v", got, err)
	}
}

func TestSandboxJobRetryBudgetSimulationLimits(t *testing.T) {
	f, _, spec := newRetryFixture(t)
	spec.Steps[0].TimeoutSeconds = 15
	spec.Steps[0].RetryMinRuntimeSeconds = 10
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	one := 1
	req := api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &one, RetryMinRuntimeSeconds: 16}
	if _, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req); err == nil {
		t.Fatal("minimum exceeds step timeout")
	}
	req.RetryMinRuntimeSeconds, req.RetryReserveSeconds = 15, 16
	if _, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", req); err == nil {
		t.Fatal("minimum and reserve exceed shared job timeout")
	}
	if _, err := f.client.SimulateSandboxJobTimeouts(t.Context(), "ci", api.SandboxJobTimeoutSimulationRequest{Step: "test", TimeoutSeconds: &one}); err == nil {
		t.Fatal("replacement step timeout below retry minimum")
	}
}
