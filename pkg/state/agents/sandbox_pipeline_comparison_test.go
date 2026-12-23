package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineComparisonReports(t *testing.T) {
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
	app, second := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'ci'),($3,$2,'local')`, app, account, second)
	now := time.Now().UTC()
	create := func(application, workflow, status string, planned, finished int) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO workflow_runs(id,app_id,workflow_name,status,finished_at) VALUES($1,$2,$3,$4,$5)`,
			id, application, workflow, status, now.Add(time.Duration(finished)*time.Minute))
		exec(`INSERT INTO sandbox_pipeline_plans(run_id,account_id,app_id,workflow_name,created_at,plan)
			VALUES ($1,$2,$3,$4,$5,'{"signature":"test","check":{"regression_gate":{"mode":"warn","max_duration_growth_percent":10},"stages":[{"name":"build"},{"name":"verify"}]}}')`,
			id, account, application, workflow, now.Add(time.Duration(planned)*time.Minute))
		return id
	}
	run := create(app, "ci", "running", 0, 0)
	only, err := s.SandboxPipelineComparisonReports(ctx, account, run, "")
	check(err)
	if len(only) != 1 || only[0].RunID != run {
		t.Fatal("no baseline expected")
	}
	create(app, "ci", "succeeded", -5, -4)
	baseline := create(app, "ci", "succeeded", -10, -2)
	create(app, "ci", "succeeded", -1, 2)
	later := create(app, "ci", "failed", 1, 3)
	foreign := create(second, "ci", "succeeded", -3, -1)
	wrong := create(app, "other", "succeeded", -3, -1)
	exec(`INSERT INTO workflow_steps(run_id,step_name,status,output) VALUES($1,'verify','failed','{"regression_gate":{"outcome":"failed","mode":"fail"}}')`, later)
	exec(`INSERT INTO workflow_steps(run_id,step_name,status,output) VALUES($1,'build','skipped','{"regression_gate":{"outcome":"not_evaluated","mode":"warn"}}'), ($1,'verify','skipped',NULL)`, baseline)
	for _, tt := range []struct{ owner, run, id, want string }{
		{account, run, "", baseline}, {account, run, later, later}, {account, run, wrong, ""}, {account, run, foreign, ""},
		{other, run, baseline, ""}, {account, run, run, ""}, {account, uuid.NewString(), baseline, ""},
	} {
		reports, err := s.SandboxPipelineComparisonReports(ctx, tt.owner, tt.run, tt.id)
		if tt.want == "" {
			if !errors.Is(err, agents.ErrNotFound) {
				t.Fatalf("unexpected scope %+v: %v", tt, err)
			}
			continue
		}
		check(err)
		if len(reports) != 2 || reports[0].RunID != run || reports[1].RunID != tt.want {
			t.Fatalf("wrong pair %+v: %+v", tt, reports)
		}
		if tt.id == later && (reports[1].GateResult == nil || reports[1].GateResult.Outcome != "failed") {
			t.Fatal("lost gate outcome")
		}
		if tt.want == baseline && (reports[1].GateResult == nil || reports[1].GateResult.Outcome != "not_evaluated") {
			t.Fatal("lost the gate recorded when filtering stopped the chain")
		}
	}
	for _, name := range []string{"build", "verify"} {
		st := agents.SandboxWorkflowStage{AppID: app, AccountID: account, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1}, SandboxJobStageLink: agents.SandboxJobStageLink{RunID: run, StepName: name}}
		check(s.EnqueueSandboxWorkflowStage(ctx, st))
		claimed, err := s.ClaimSandboxWorkflowStage(ctx)
		check(err)
		if claimed.EvaluateGate != (name == "verify") {
			t.Fatalf("wrong gate stage %+v", claimed)
		}
		check(s.FinishSandboxWorkflowStage(ctx, claimed))
	}
}
