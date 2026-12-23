package sandboxes_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Simulate elapsed time between preparing the starting receipt and /exec.
type delayedRetryStore struct {
	*sandboxJobFixtureStore
	afterSave func()
}

func (s *delayedRetryStore) SaveSandboxJob(ctx context.Context, job agentstore.SandboxJob, delay time.Duration, release bool) error {
	if err := s.sandboxJobFixtureStore.SaveSandboxJob(ctx, job, delay, release); err != nil {
		return err
	}
	if !release && job.State == api.SandboxJobStarting && job.Progress.Steps[0].Attempts == 2 {
		s.afterSave()
	}
	return nil
}

func TestSandboxJobRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		minimum, reserve, backoff, capSeconds int
		late, save                            time.Duration
		retryMS                               int
		skipReason                            string
		dispatchSkip                          bool
	}{
		{"exact minimum", 20, 5, 4, 0, 0, 0, 20000, "", false},
		{"smaller step cap", 12, 5, 4, 12, 0, 0, 12000, "", false},
		{"backoff consumes minimum", 21, 5, 4, 0, 0, 0, 0, "retry_min_runtime", false},
		{"reserve alone", 0, 26, 4, 0, 0, 0, 0, "retry_reserve", false},
		{"late worker", 20, 5, 4, 0, 4 * time.Second, 0, 0, "retry_min_runtime", true},
		{"without delay", 29, 0, 0, 0, 0, 0, 0, "retry_min_runtime", true},
		{"slow checkpoint", 20, 5, 4, 0, 0, time.Millisecond, 0, "retry_min_runtime", true},
		{"adjust timeout after checkpoint", 0, 5, 4, 0, 0, 250 * time.Millisecond, 19750, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStepFixture(t)
			f.failed = "test"
			f.request.Steps = []api.SandboxJobStep{
				{Name: "test", Command: []string{"test"}, Retries: 1, RetryMinRuntimeSeconds: tc.minimum, RetryReserveSeconds: tc.reserve, RetryBackoffSeconds: tc.backoff, TimeoutSeconds: tc.capSeconds},
				{Name: "diagnostic", Command: []string{"diagnostic"}, If: api.SandboxJobIfFailure},
				{Name: "cleanup", Command: []string{"cleanup"}, If: api.SandboxJobIfAlways},
			}
			f.submit(t)
			if tc.save > 0 {
				f.h.Jobs = &delayedRetryStore{f.jobs, func() { f.now = f.now.Add(tc.save) }}
			}
			for range 3 {
				f.tick(t)
			}
			f.now = f.now.Add(tc.late)
			job := f.finish(t)
			want := []string{"test", "diagnostic", "cleanup"}
			attempts := 1
			if tc.retryMS != 0 {
				want = []string{"test", "test", "diagnostic", "cleanup"}
				attempts++
			}
			if job.State != api.SandboxJobFailed || job.ExitCode == nil || *job.ExitCode != 7 || !slices.Equal(f.commands, want) {
				t.Fatalf("commands %v, job %+v", f.commands, job)
			}
			step := job.Steps[0]
			firstMS := 30000
			if tc.capSeconds > 0 {
				firstMS = tc.capSeconds * 1000
			}
			if step.Attempts != attempts || len(step.AttemptHistory) != attempts || step.ExitCode == nil || *step.ExitCode != 7 ||
				step.State != api.SandboxJobFailed || f.timeouts[0] != firstMS || step.AttemptHistory[0].TimeoutMS != firstMS {
				t.Fatalf("step %+v, limits %v", step, f.timeouts)
			}
			a := step.AttemptHistory[0]
			if tc.retryMS != 0 {
				if a.RetryAt == nil || a.RetrySkippedAt != nil || f.timeouts[1] != tc.retryMS || step.AttemptHistory[1].TimeoutMS != tc.retryMS {
					t.Fatalf("retry limits %v, history %+v", f.timeouts, step.AttemptHistory)
				}
			} else if a.RetryReason != tc.skipReason || (a.RetryAt != nil) != tc.dispatchSkip || (a.RetrySkippedAt != nil) != tc.dispatchSkip ||
				!step.FinishedAt.Equal(*a.FinishedAt) || step.DurationMS != a.DurationMS {
				t.Fatalf("skipped retry %+v", step)
			}
		})
	}
}

func TestSandboxJobRetryBudgetExponential(t *testing.T) {
	f := newStepFixture(t)
	f.failed = "test"
	f.request.Steps = []api.SandboxJobStep{
		{Name: "test", Command: []string{"test"}, Retries: 2, RetryBackoff: api.SandboxJobRetryExponential,
			RetryBackoffSeconds: 3, RetryReserveSeconds: 5, RetryMinRuntimeSeconds: 15},
	}
	f.submit(t)
	job := f.finish(t)
	// The second backoff grows to six seconds and leaves only 14 to run.
	if !slices.Equal(f.timeouts, []int{30000, 21000}) || job.Steps[0].Attempts != 2 ||
		job.Steps[0].AttemptHistory[1].RetryReason != "retry_min_runtime" || job.Steps[0].AttemptHistory[1].RetryAt != nil {
		t.Fatalf("second retry budget %+v, limits %v", job.Steps, f.timeouts)
	}
}

func TestSandboxJobRetryBudgetExpired(t *testing.T) {
	f := newStepFixture(t)
	f.failed = "test"
	f.request.Steps = []api.SandboxJobStep{
		{Name: "test", Command: []string{"test"}, Retries: 1, RetryMinRuntimeSeconds: 1, RetryBackoffSeconds: 2},
		{Name: "cleanup", Command: []string{"cleanup"}, If: api.SandboxJobIfAlways},
	}
	f.submit(t)
	for range 3 {
		f.tick(t)
	}
	f.now = f.now.Add(time.Minute)
	job := f.finish(t)
	a := job.Steps[0].AttemptHistory[0]
	if len(f.commands) != 1 || job.Failure == nil || job.Failure.Code != api.SandboxJobFailureTimeBudget ||
		job.ExitCode == nil || *job.ExitCode != 7 || a.RetryReason != "insufficient_time" || a.RetrySkippedAt == nil {
		t.Fatalf("expired retry %+v", job)
	}
}

func TestSandboxJobRetryBudgetFinalStep(t *testing.T) {
	f := newStepFixture(t)
	f.failed = "test"
	f.request.Steps = []api.SandboxJobStep{{Name: "test", Command: []string{"test"}, Retries: 2, RetryReserveSeconds: 28}}
	f.submit(t)
	job := f.finish(t)
	if len(f.commands) != 1 || job.State != api.SandboxJobFailed || job.ExitCode == nil || *job.ExitCode != 7 ||
		job.Steps[0].AttemptHistory[0].RetryReason != "retry_reserve" || job.Steps[0].AttemptHistory[0].RetrySkippedAt == nil {
		t.Fatalf("final skipped dispatch lost original failure %+v", job)
	}
}
