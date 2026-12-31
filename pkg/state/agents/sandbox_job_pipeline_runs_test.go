// adr: 20261223224611
package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobPipelineRuns(t *testing.T) {
	f := newPullRequestRuns(t, "ci")
	ctx, a, b := t.Context(), pullRequestSHA("a"), pullRequestSHA("b")
	trigger := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main"}, Workflow: "release"}
	f.ok(f.PutSandboxJobTrigger(ctx, account, "ci", triggerRepositoryID, trigger, 32))
	if got, err := f.SandboxJobTrigger(ctx, account, "ci"); err != nil || got.Workflow != "release" {
		t.Fatalf("read trigger %+v %v", got, err)
	}
	f.record(a, nil)
	run := f.claim()
	if run.Workflow != "release" || run.WorkflowRunID != "" {
		t.Fatalf("claimed %+v", run)
	}
	if _, err := f.FindSandboxJobPullRequestWorkflow(ctx, run); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("found a workflow run that never started: %v", err)
	}

	exec := func(q string, args ...any) { t.Helper(); _, err := f.pool.Exec(ctx, q, args...); f.ok(err) }
	app, manual := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'pipeline')`, app, account)
	insert := func(id, key string) {
		t.Helper()
		exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name,create_idempotency_key,definition_snapshot)
			VALUES ($1,$2,'running','release',$3,'{"name":"release","steps":[{"name":"unit"},{"name":"build"}]}')`, id, app, key)
	}
	insert(manual, "mine")
	id := uuid.NewString()
	insert(id, run.Key())
	if source, err := f.SandboxPipelineSource(ctx, account, manual); err != nil || source != nil {
		t.Fatalf("a manual run has source %+v %v", source, err)
	}
	source, err := f.SandboxPipelineSource(ctx, account, id)
	if err != nil || source == nil || source.HeadSHA != a || source.Number != 5 || source.RunID != run.RunID || source.InstallationID != 7 || source.Repository != "acme/api" ||
		source.Definition != "ci" || source.RepositoryID != triggerRepositoryID {
		t.Fatalf("source %+v %v", source, err)
	}
	if found, err := f.FindSandboxJobPullRequestWorkflow(ctx, run); err != nil || found != id {
		t.Fatalf("found %q %v", found, err)
	}
	f.ok(f.StartSandboxJobPullRequestWorkflow(ctx, run, id))
	f.idle("while the pipeline runs")

	// The run is due when the pipeline ended and its last sandbox is gone.
	exec(`INSERT INTO workflow_steps(run_id,step_name,status,output,started_at,finished_at)
		VALUES ($1,'build','failed','{"state":"failed","job_id":"job","error_code":"command_exit"}',now()-interval '3 seconds',now())`, id)
	stage := agents.SandboxWorkflowStage{AppID: app, AccountID: account, Target: api.WorkflowSandboxStep{Definition: "ci", Revision: 1},
		SandboxJobStageLink: agents.SandboxJobStageLink{RunID: id, StepName: "build"}}
	f.ok(f.EnqueueSandboxWorkflowStage(ctx, stage))
	exec(`UPDATE workflow_runs SET status='failed', finished_at=now() WHERE id=$1`, id)
	f.idle("while a stage's sandbox closes")
	if p, err := f.SandboxPipelineProgress(ctx, account, id); err != nil || !p.Open || !p.Done() || p.Cancelled || len(p.Stages) != 2 ||
		p.Stages[0].Status != "pending" || p.Failed() == nil || p.Failed().Name != "build" || p.Failed().Result.ErrorCode != "command_exit" || p.Failed().Duration < 2*time.Second || !p.Tested() {
		t.Fatalf("progress %+v %v", p, err)
	}
	f.ok(f.FinishSandboxWorkflowStage(ctx, stage))
	run = f.claim()
	if run.WorkflowRunID != id || run.State != agents.SandboxJobPullRequestRunning {
		t.Fatalf("claimed %+v", run)
	}
	f.ok(f.FinishSandboxJobPullRequestRun(ctx, run, agents.SandboxJobPullRequestFailure, "command_exit"))
	if _, err := f.SandboxPipelineSource(ctx, account, id); !errors.Is(err, agents.ErrSandboxPipelineSourceGone) {
		t.Fatalf("an ended run still names a commit: %v", err)
	}

	check, err := f.ClaimSandboxJobPullRequestCheck(ctx, true)
	if err != nil || check.Workflow != "release" || check.WorkflowRunID != id {
		t.Fatalf("Check %+v %v", check, err)
	}

	// Re-run starts another workflow run.
	n, err := f.RerunSandboxJobPullRequest(ctx, account, agents.SandboxJobPullRequestRerun{Repository: "acme/api", RepositoryID: triggerRepositoryID, InstallationID: 7, HeadSHA: a})
	if err != nil || n != 1 {
		t.Fatalf("re-ran %d %v", n, err)
	}
	again := f.claim()
	if again.WorkflowRunID != "" || again.Workflow != "release" || again.Key() == run.Key() {
		t.Fatalf("re-run %+v", again)
	}
	if _, err := f.SandboxPipelineSource(ctx, "00000000-0000-0000-0000-0000000000ff", id); !errors.Is(err, agents.ErrWorkflowStageInactive) {
		t.Fatalf("another account read the source: %v", err)
	}
	f.record(b, nil)
	next := f.claim()
	if next.HeadSHA != b { // The event also made the older run due.
		f.ok(f.DelaySandboxJobPullRequestRun(ctx, next, time.Hour, ""))
		next = f.claim()
	}
	if next.HeadSHA != b || next.Workflow != "release" {
		t.Fatalf("next commit %+v", next)
	}
}

func TestSandboxPipelinePullRequestIsNoBaseline(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	app := uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'baseline')`, app, account)
	run := func(age int, source string) {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name,finished_at) VALUES ($1,$2,'succeeded','ci',now()-make_interval(mins=>$3::int))`, id, app, age)
		exec(`INSERT INTO workflow_steps(run_id,step_name,status) VALUES ($1,'unit','succeeded')`, id)
		exec(`INSERT INTO sandbox_pipeline_plans(run_id,account_id,app_id,workflow_name,plan) VALUES ($1,$2,$3,'ci',$4::jsonb)`, id, account, app, source)
	}
	run(3, `{"signature":"manual"}`)
	run(2, `{"signature":"push","source":{"run_id":"r","number":0,"branch":"main"}}`)
	run(1, `{"signature":"pull request","source":{"run_id":"r","number":5}}`)
	plan, err := s.LastSuccessfulSandboxPipelinePlan(ctx, account, app, "ci")
	if err != nil || plan == nil || plan.Signature != "push" {
		t.Fatalf("baseline %+v %v", plan, err)
	}
}
