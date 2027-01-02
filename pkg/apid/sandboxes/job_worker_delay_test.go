package sandboxes

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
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
		quick bool
		want  time.Duration
	}{
		"worked":         {nil, false, 0},
		"quick job":      {agentstore.ErrNotFound, true, jobQuickDelay},
		"idle or slow":   {agentstore.ErrNotFound, false, jobStepDelay},
		"error":          {errors.New("database is down"), true, jobStepDelay},
		"lease was lost": {agentstore.ErrSandboxJobLeaseLost, true, jobStepDelay},
	} {
		t.Run(name, func(t *testing.T) {
			if got := jobLoopWait(tc.err, tc.quick); got != tc.want {
				t.Fatalf("wait %v, want %v", got, tc.want)
			}
		})
	}
}

// closingStore holds one job whose sandbox never finishes closing.
type closingStore struct {
	Store
	SandboxJobStore
	job    agentstore.SandboxJob
	due    time.Time
	claims int
}

func (s *closingStore) claim(context.Context) (agentstore.SandboxJob, error) {
	s.claims++
	if time.Now().Before(s.due) {
		return agentstore.SandboxJob{}, agentstore.ErrNotFound
	}
	return s.job, nil
}

func (s *closingStore) SaveSandboxJob(_ context.Context, job agentstore.SandboxJob, delay time.Duration, _ bool) error {
	s.job, s.due = job, time.Now().Add(delay)
	return nil
}

func (s *closingStore) CloseSandbox(context.Context, string, string) (agentstore.Sandbox, error) {
	return agentstore.Sandbox{State: agentstore.SandboxReady}, nil
}

// A worker asks often for a job's first seconds only. Following a long one
// costs hardly more than being idle.
func TestLongJobClaimsRarely(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &closingStore{job: agentstore.SandboxJob{ID: "job", State: api.SandboxJobClosing}}
		s.job.Progress.Timeline = []api.SandboxJobPhase{{Name: api.SandboxJobPhaseCleanup, StartedAt: time.Now()}}
		h := &Handler{Store: s, Jobs: s}
		ctx, stop := context.WithCancel(t.Context())
		go h.runJobLoop(ctx, s.claim, false, 0)
		time.Sleep(jobQuickWindow)
		if s.claims < 20 {
			t.Errorf("%d claims in the first seconds", s.claims)
		}
		time.Sleep(time.Minute)
		before := s.claims
		time.Sleep(time.Minute)
		if n := s.claims - before; n > 61 {
			t.Errorf("%d claims a minute for a long job", n)
		}
		stop()
		synctest.Wait()
	})
}
