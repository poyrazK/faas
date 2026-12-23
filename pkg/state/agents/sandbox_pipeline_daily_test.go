package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineDailyAdmission(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, q, args...); check(err) }
	app := uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'daily')`, app, account)
	const full int64 = 30 * 1024 * 1000
	policy := &api.SandboxPipelineUsagePolicy{DailyRuns: 1, DailyComputeMBSeconds: full / 1000, OnExceeded: "reject"}
	read := func(workflow string) api.SandboxPipelineDailyUsage {
		t.Helper()
		d, err := s.SandboxPipelineDailyUsage(ctx, account, app, workflow, policy)
		check(err)
		return d
	}
	stage := func(name string, p *api.SandboxPipelineUsagePolicy) agents.SandboxWorkflowStage {
		t.Helper()
		st := agents.SandboxWorkflowStage{AppID: app, AccountID: account, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1},
			SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "verify"}}
		exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name) VALUES ($1,$2,'running',$3)`, st.RunID, app, name)
		check(s.EnqueueSandboxWorkflowStage(ctx, st))
		_, err := s.LockSandboxPipelinePlan(ctx, st, &agents.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{
			UsagePolicy: p, Stages: []api.SandboxPipelineStage{{Name: "verify", RAMMB: 1024, TimeoutSeconds: 30}, {Name: "build", RAMMB: 1024, TimeoutSeconds: 30}},
		}})
		check(err)
		return st
	}
	submit := func(st agents.SandboxWorkflowStage) (agents.SandboxJob, error) {
		req := agents.SandboxJobInput{WorkflowStage: &st.SandboxJobStageLink, CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, TimeoutSeconds: 30}}
		return s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 100}), st.Key(), req, time.Now().Add(time.Hour))
	}
	var rejected *agents.SandboxPipelineDailyRejection
	if _, err := s.SetSandboxPipelineAppPolicy(ctx, other, app, policy); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign write %v", err)
	}
	if _, err := s.SandboxPipelineDailyUsage(ctx, other, app, "", nil); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("foreign read %v", err)
	}
	empty, err := s.SetSandboxPipelineAppPolicy(ctx, account, app, policy)
	check(err)
	if empty.App.Runs != 0 || *empty.App.RemainingRuns != 1 || *empty.App.RemainingComputeMBMillis != full ||
		!empty.ResetAt.Equal(time.Now().UTC().Truncate(24*time.Hour).Add(24*time.Hour)) {
		t.Fatalf("empty %+v", empty)
	}

	// Different workflows compete for one app slot, even without local limits.
	first, second := stage("ci", nil), stage("release", nil)
	type result struct {
		stage agents.SandboxWorkflowStage
		job   agents.SandboxJob
		err   error
	}
	done := make(chan result, 2)
	start := make(chan struct{})
	for _, st := range []agents.SandboxWorkflowStage{first, second} {
		go func() { <-start; j, err := submit(st); done <- result{st, j, err} }()
	}
	close(start)
	win, lose := <-done, <-done
	if win.err != nil {
		win, lose = lose, win
	}
	check(win.err)
	if !errors.As(lose.err, &rejected) || len(rejected.Violations) != 2 || rejected.Violations[0].Scope != "app" {
		t.Fatalf("race: %v %+v", lose.err, rejected)
	}
	if _, err = s.SandboxJobByKey(ctx, account, lose.stage.Key()); !errors.Is(err, agents.ErrNotFound) {
		t.Fatal("rejected job was admitted")
	}
	replay, err := submit(win.stage)
	check(err)
	d := read("ci")
	if replay.ID != win.job.ID || d.App.Runs != 1 || d.App.ReservedComputeMBMillis != full || *d.App.RemainingComputeMBMillis != 0 {
		t.Fatalf("lost or duplicate reservation %+v", d)
	}

	// Simulate a lost completion acknowledgement and a very late replay.
	finish := func(job agents.SandboxJob, elapsed time.Duration) {
		t.Helper()
		job.State = api.SandboxJobSucceeded
		job.Progress.TimeoutSeconds = 30
		now := time.Now()
		if elapsed > 0 {
			job.Progress.Timeline = []api.SandboxJobPhase{{Name: api.SandboxJobPhaseCommand, StartedAt: now.Add(-elapsed), FinishedAt: &now}}
		}
		check(s.SettleSandboxPipelineAttempt(ctx, job))
	}
	finish(win.job, 2500*time.Millisecond)
	finish(win.job, 10*time.Second)
	d = read("ci")
	if d.App.ReservedComputeMBMillis != 0 || d.App.UsedComputeMBMillis != 2560000 || *d.App.RemainingComputeMBMillis != full-2560000 {
		t.Fatalf("settlement %+v", d)
	}
	// A later stage uses no second run slot, but must still reserve compute.
	check(s.FinishSandboxWorkflowStage(ctx, win.stage))
	next := win.stage
	next.StepName = "build"
	next.PreviousJobID = win.job.ID
	check(s.EnqueueSandboxWorkflowStage(ctx, next))
	if _, err = submit(next); !errors.As(err, &rejected) || len(rejected.Violations) != 1 || rejected.Violations[0].Metric != "compute_mb_ms" {
		t.Fatalf("stage limit %v %+v", err, rejected)
	}
	warn := *policy
	warn.OnExceeded = "warn"
	_, err = s.SetSandboxPipelineAppPolicy(ctx, account, app, &warn)
	check(err)
	j, err := submit(next)
	check(err)
	if len(j.Request.UsageViolations) != 1 || j.Request.UsageViolations[0].Action != "warn" {
		t.Fatalf("warnings %+v", j.Request.UsageViolations)
	}
	finish(j, 0) // Dispatch without a complete timeline retains the full reservation.
	d, err = s.SetSandboxPipelineAppPolicy(ctx, account, app, nil)
	check(err)
	if d.App.Policy != nil || d.App.Runs != 1 || d.App.UsedComputeMBMillis != full+2560000 || d.App.ReservedComputeMBMillis != 0 {
		t.Fatalf("policy removal %+v", d)
	}

	active, inactive := "ci", "release"
	if win.stage.RunID != first.RunID {
		active, inactive = inactive, active
	}
	if read(inactive).Workflow.Runs != 0 || read(active).Workflow.Runs != 1 {
		t.Fatal("workflow counts crossed scopes")
	}
	if _, err = submit(stage(active, policy)); !errors.As(err, &rejected) || rejected.Violations[0].Scope != "workflow" {
		t.Fatalf("local cap %v %+v", err, rejected)
	}
	late, err := submit(stage(inactive, policy))
	check(err)
	// Deleting a run cannot restore the daily allowance.
	exec(`DELETE FROM workflow_runs WHERE id=$1`, win.stage.RunID)
	if read(active).Workflow.Runs != 1 {
		t.Fatal("deletion reset usage")
	}

	// Move the first day's reservations to yesterday. A job finishing across
	// midnight must never settle against another day's outstanding reservation.
	exec(`UPDATE sandbox_pipeline_daily_usage SET usage_day=usage_day-1`)
	exec(`UPDATE sandbox_pipeline_plans SET last_admitted_on=last_admitted_on-1`)
	exec(`UPDATE sandbox_pipeline_attempts SET admitted_on=admitted_on-1`)
	_, err = s.SetSandboxPipelineAppPolicy(ctx, account, app, policy)
	check(err)
	fresh, err := submit(stage(inactive, policy))
	check(err)
	finish(late, 3*time.Second)
	d = read(inactive)
	if d.App.Runs != 1 || d.App.ReservedComputeMBMillis != full || d.App.UsedComputeMBMillis != 0 {
		t.Fatalf("crossed days %+v", d)
	}
	finish(fresh, 45*time.Second)
	check(s.PruneSandboxJobs(ctx))
	if read(inactive).App.UsedComputeMBMillis != full {
		t.Fatal("overcharged beyond reservation")
	}
	var old int
	check(pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_pipeline_daily_usage WHERE usage_day<(now() AT TIME ZONE 'UTC')::date`).Scan(&old))
	if old != 0 {
		t.Fatal("old daily counters not pruned")
	}
}
