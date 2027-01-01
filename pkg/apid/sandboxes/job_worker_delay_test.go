package sandboxes

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestNextJobDelay(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	running := func(phase, step time.Duration) agentstore.SandboxJob {
		job := agentstore.SandboxJob{State: api.SandboxJobRunning}
		job.Progress.Timeline = []api.SandboxJobPhase{{Name: api.SandboxJobPhaseCommand, StartedAt: *ago(phase)}}
		if step > 0 {
			job.Progress.Steps = []api.SandboxJobStepResult{{State: api.SandboxJobRunning, StartedAt: ago(step)}}
		}
		return job
	}
	retry := running(time.Minute, time.Minute)
	retry.State = api.SandboxJobReady
	at := now.Add(2500 * time.Millisecond)
	retry.Progress.Steps[0].State = api.SandboxJobStepPending
	retry.Progress.Steps[0].AttemptHistory = []api.SandboxJobStepAttempt{{RetryAt: &at}}
	for name, tc := range map[string]struct {
		job  agentstore.SandboxJob
		step func(*agentstore.SandboxJob)
		want time.Duration
	}{
		"state changed": {running(time.Minute, 0), func(j *agentstore.SandboxJob) { j.State = api.SandboxJobClosing }, 0},
		"phase started": {running(time.Minute, 0), func(j *agentstore.SandboxJob) {
			j.Progress.Timeline = append(j.Progress.Timeline, api.SandboxJobPhase{})
		}, 0},
		"cache path restored": {running(time.Minute, 0), func(j *agentstore.SandboxJob) {
			j.Progress.Cache = append(j.Progress.Cache, agentstore.SandboxJobCacheProgress{})
		}, 0},
		"artifact saved": {running(time.Minute, 0), func(j *agentstore.SandboxJob) {
			j.Progress.Artifacts = append(j.Progress.Artifacts, api.SandboxJobArtifact{})
		}, 0},
		"new command":  {running(3*time.Second, 0), nil, jobQuickDelay},
		"long command": {running(time.Minute, 0), nil, jobStepDelay},
		"new step":     {running(time.Minute, 3*time.Second), nil, jobQuickDelay},
		"long step":    {running(time.Minute, 30*time.Second), nil, jobStepDelay},
		"retry wait": {retry, func(j *agentstore.SandboxJob) {
			j.Progress.Cache = append(j.Progress.Cache, agentstore.SandboxJobCacheProgress{})
		}, 3 * time.Second},
		"no phase yet": {agentstore.SandboxJob{State: api.SandboxJobQueued}, nil, jobStepDelay},
	} {
		t.Run(name, func(t *testing.T) {
			before := markJob(&tc.job)
			if tc.step != nil {
				tc.step(&tc.job)
			}
			if got := nextJobDelay(before, &tc.job, now); got != tc.want {
				t.Fatalf("delay %v, want %v", got, tc.want)
			}
		})
	}
}

func TestJobLoopWait(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		since time.Duration
		want  time.Duration
	}{
		"worked":          {nil, 0, 0},
		"idle after work": {agentstore.ErrNotFound, time.Second, jobQuickDelay},
		"idle":            {agentstore.ErrNotFound, time.Minute, jobStepDelay},
		"error":           {errors.New("database is down"), time.Second, jobStepDelay},
		"lease lost":      {agentstore.ErrSandboxJobLeaseLost, time.Second, jobStepDelay},
	} {
		t.Run(name, func(t *testing.T) {
			if got := jobLoopWait(tc.err, tc.since); got != tc.want {
				t.Fatalf("wait %v, want %v", got, tc.want)
			}
		})
	}
}
