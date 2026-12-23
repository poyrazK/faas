package agents_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobPipelineDispatch(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	app := uuid.NewString()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, q, args...); check(err) }
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'dispatch')`, app, account)
	makeStage := func(order int, branch string, delay int, cancel bool, want error) agents.SandboxWorkflowStage {
		t.Helper()
		stage := agents.SandboxWorkflowStage{AppID: app, AccountID: account, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1},
			SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "verify"}}
		exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name,definition_snapshot) VALUES ($1,$2,'running','ci','{"name":"ci"}')`, stage.RunID, app)
		exec(`INSERT INTO workflow_steps(run_id,step_name,status) VALUES ($1,'verify','awaiting_event')`, stage.RunID)
		if order > 0 {
			exec(`INSERT INTO workflow_event_receipts(run_id,outbox_id) VALUES ($1,$2)`, stage.RunID, order)
		}
		check(s.EnqueueSandboxWorkflowStage(ctx, stage))
		plan := &agents.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{
			Supersession: &api.SandboxPipelineSupersession{Policy: "latest_only", Scope: "branch", DebounceSeconds: delay, CancelInProgress: cancel},
			Stages:       []api.SandboxPipelineStage{{Name: "verify", RAMMB: 1024, TimeoutSeconds: 30, Repository: "acme/app", Ref: branch}},
		}}
		_, err := s.LockSandboxPipelinePlan(ctx, stage, plan)
		if !errors.Is(err, want) {
			t.Fatalf("order %d: lock returned %v, want %v", order, err, want)
		}
		return stage
	}
	report := func(stage agents.SandboxWorkflowStage) agents.SandboxPipelineReport {
		t.Helper()
		reports, err := s.SandboxPipelineReports(ctx, account, stage.RunID)
		check(err)
		return reports[0]
	}
	submit := func(stage agents.SandboxWorkflowStage) error {
		req := agents.SandboxJobInput{WorkflowStage: &stage.SandboxJobStageLink, CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, TimeoutSeconds: 30}}
		_, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), stage.Key(), req, time.Now().Add(time.Hour))
		return err
	}
	held := agents.ErrSandboxPipelineDebouncing
	first := makeStage(10, "main", 120, false, held)
	if err := submit(first); !errors.Is(err, agents.ErrWorkflowStageInactive) {
		t.Fatalf("early admission %v", err)
	}
	manual := makeStage(0, "main", 120, true, nil)
	otherBranch := makeStage(11, "dev", 120, true, held)
	newest := makeStage(13, "refs/heads/main", 120, true, held)
	late := makeStage(12, "main", 120, true, agents.ErrWorkflowStageInactive)
	for _, old := range []agents.SandboxWorkflowStage{first, late} {
		r := report(old)
		if r.SupersededBy != newest.RunID || r.Status != "failed" || r.Statuses["verify"] != "skipped" || len(r.Attempts) != 0 {
			t.Fatalf("obsolete run: %+v", r)
		}
		if err := submit(old); !errors.Is(err, agents.ErrWorkflowStageInactive) {
			t.Fatalf("stale admission: %v", err)
		}
	}
	if report(manual).DebounceUntil != nil || report(manual).Status != "running" || report(otherBranch).Status != "running" || report(newest).DebounceUntil == nil {
		t.Fatal("manual or unrelated dispatch affected")
	}
	exec(`UPDATE sandbox_pipeline_dispatch SET ready_at=now()-interval '1 second' WHERE run_id=$1`, newest.RunID)
	check(submit(newest))
	protected := makeStage(14, "main", 0, false, nil)
	if report(newest).Status != "running" {
		t.Fatal("running job cancelled by default")
	}
	final := makeStage(15, "main", 0, true, nil)
	if report(newest).SupersededBy != final.RunID || report(protected).SupersededBy != final.RunID {
		t.Fatal("opted-in running or pending run not superseded")
	}
	job, err := s.SandboxJobByKey(ctx, account, newest.Key())
	check(err)
	if !job.CancelRequested {
		t.Fatal("owner job cancellation not requested")
	}

	// Supersession and queue promotion must serialize on the account lock.
	// A stale waiter must never become runnable after its run is cancelled.
	admission := sandboxAdmission(agents.SandboxAdmission{QueuedMax: 5})
	req := agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		Command: []string{"test"}, TimeoutSeconds: 30, Concurrency: &api.SandboxJobConcurrency{Group: "ci", Policy: api.SandboxJobQueueFIFO},
	}}
	_, err = s.CreateSandboxJob(ctx, admission, "independent", req, time.Now().Add(time.Hour))
	check(err)
	req.WorkflowStage = &final.SandboxJobStageLink
	waiting, err := s.CreateSandboxJob(ctx, admission, final.Key(), req, time.Now().Add(time.Hour))
	check(err)
	if waiting.View().Queue == nil {
		t.Fatal("expected held job")
	}
	replacement := makeStage(16, "main", 0, false, nil)
	waiting, err = s.SandboxJobByKey(ctx, account, final.Key())
	check(err)
	if report(final).SupersededBy != replacement.RunID || waiting.State != api.SandboxJobCancelled {
		t.Fatal("obsolete waiter left claimable")
	}
}

func TestSandboxJobInfrastructureRetry(t *testing.T) {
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
	stage := agents.SandboxWorkflowStage{AppID: uuid.NewString(), AccountID: account, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1},
		SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "verify"}}
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'retry')`, stage.AppID, account)
	exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name) VALUES ($1,$2,'running','ci')`, stage.RunID, stage.AppID)
	exec(`INSERT INTO workflow_steps(run_id,step_name,status) VALUES ($1,'verify','awaiting_event')`, stage.RunID)
	check(s.EnqueueSandboxWorkflowStage(ctx, stage))
	_, err := s.LockSandboxPipelinePlan(ctx, stage, &agents.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{
		Budget: &api.SandboxPipelineBudget{MaxDurationSeconds: 35},
		Stages: []api.SandboxPipelineStage{{Name: "verify", InfrastructureRetries: 2, RAMMB: 1024, TimeoutSeconds: 30}},
	}})
	check(err)
	event := stage.EventName()
	for i := 0; i <= 2; i++ {
		stage, err = s.ClaimSandboxWorkflowStage(ctx)
		check(err)
		if stage.InfrastructureRetry != i || stage.JobID != "" || stage.EventName() != event {
			t.Fatalf("wrong wakeup: %+v", stage)
		}
		req := agents.SandboxJobInput{WorkflowStage: &stage.SandboxJobStageLink, CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, TimeoutSeconds: 30}}
		req.Ref = strings.Repeat("a", 40)
		req.Repository = "acme/app"
		created, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), stage.Key(), req, time.Now().Add(time.Hour))
		check(err)
		daily, err := s.SandboxPipelineDailyUsage(ctx, account, stage.AppID, "ci", nil)
		check(err)
		if daily.App.Runs != 1 || daily.App.ReservedComputeMBMillis != 30*1024*1000 || daily.App.UsedComputeMBMillis != 0 {
			t.Fatalf("incorrect retry allowance for attempt %d: %+v", i, daily)
		}
		job, err := s.ClaimSandboxJob(ctx)
		check(err)
		if job.ID != created.ID || job.View().InfrastructureRetry != i {
			t.Fatal("wrong attempt claimed")
		}
		job.State = api.SandboxJobFailed
		job.Progress.Failure = &api.SandboxJobFailure{Code: api.SandboxJobFailureNodeEvacuated, Phase: api.SandboxJobPhaseProvisioning}
		job.Progress.Outcome = &api.SandboxJobOutcome{CommandStatus: api.SandboxJobCommandNotStarted}
		check(s.SaveSandboxJob(ctx, job, 0, true))
		check(s.SettleSandboxPipelineAttempt(ctx, job))
		scheduled, err := s.RetrySandboxWorkflowStage(ctx, stage, job)
		check(err)
		if scheduled != (i < 2) {
			t.Fatalf("attempt %d scheduled=%v", i, scheduled)
		}
		if !scheduled {
			exec(`UPDATE sandbox_jobs SET expires_at=now()-interval '1 second' WHERE id=$1`, job.ID)
			check(s.PruneSandboxJobs(ctx))
			if _, err = s.SandboxJobByKey(ctx, account, stage.Key()); err != nil {
				t.Fatalf("lost pending retry result: %v", err)
			}
			check(s.FinishSandboxWorkflowStage(ctx, stage))
			check(s.PruneSandboxJobs(ctx))
			if _, err = s.SandboxJobByKey(ctx, account, stage.Key()); !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("retained closed retry result: %v", err)
			}
			break
		}
		repeat, err := s.RetrySandboxWorkflowStage(ctx, stage, job)
		check(err)
		if !repeat {
			t.Fatal("stale worker could publish a failure")
		}
		if _, err = s.ClaimSandboxWorkflowStage(ctx); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("claimed during backoff: %v", err)
		}
		reports, err := s.SandboxPipelineReports(ctx, account, stage.RunID)
		check(err)
		r := reports[0]
		if len(r.Retries) != i+1 || r.Retries[i].JobID != job.ID || len(r.Attempts) != i+1 || *r.Balance().DurationMS != 35000 {
			t.Fatalf("bad retry accounting: %+v", r)
		}
		exec(`UPDATE sandbox_pipeline_retries SET retry_at=now()-interval '1 second' WHERE event_name=$1`, event)
		exec(`UPDATE sandbox_workflow_stages SET next_at=now() WHERE event_name=$1`, event)
	}
}
