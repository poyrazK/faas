package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineGateHistory(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	app, second := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'ci'),($3,$2,'other')`, app, account, second)
	now := time.Now().UTC()
	create := func(application, workflow, status string, planned, finished int) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO workflow_runs(id,app_id,workflow_name,status,finished_at) VALUES($1,$2,$3,$4,$5)`,
			id, application, workflow, status, now.Add(time.Duration(finished)*time.Minute))
		exec(`INSERT INTO sandbox_pipeline_plans(run_id,account_id,app_id,workflow_name,created_at,plan)
			VALUES ($1,$2,$3,$4,$5,'{"signature":"test","check":{"regression_gate":{"mode":"fail","max_duration_growth_percent":0},"stages":[{"name":"test"}]}}')`,
			id, account, application, workflow, now.Add(time.Duration(planned)*time.Minute))
		return id
	}
	history := func(run string, window int) []agents.SandboxPipelineGateSample {
		t.Helper()
		got, err := s.SandboxPipelineGateHistory(ctx, account, run, window)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	active := create(app, "ci", "running", -4, 0)
	if got := history(active, 20); len(got) != 0 {
		t.Fatal("included an active run")
	}
	lateFinish := create(app, "ci", "succeeded", -12, -3)
	earlyFinish := create(app, "ci", "succeeded", -10, -7)
	create(app, "ci", "succeeded", -8, 2)
	failure := create(app, "ci", "failed", -6, -5)
	recorded := create(app, "ci", "failed", -2, -1)
	anchor := create(app, "ci", "succeeded", 0, 1)
	create(app, "ci", "succeeded", 2, 3)
	create(second, "ci", "succeeded", -1, 0)
	create(app, "other", "succeeded", -1, 0)
	exec(`INSERT INTO workflow_steps(run_id,step_name,status,output) VALUES($1,'test','failed',
		jsonb_build_object('regression_gate',jsonb_build_object('mode','fail','outcome','failed','baseline_run_id',$2::text)))`, recorded, earlyFinish)
	exec(`INSERT INTO workflow_steps(run_id,step_name,status) VALUES ($1,'test','succeeded')`, anchor)
	exec(`INSERT INTO sandbox_pipeline_attempts(run_id,generation,step_name,job_id,usage)
		VALUES ($1,0,'test',$2,'{"command_ms":1200,"peak_mb":123,"artifact_bytes":500}')`, anchor, uuid.NewString())
	exec(`INSERT INTO sandbox_pipeline_retries(event_name,attempt,run_id,generation,step_name,job_id,reason,retry_at)
		VALUES ('retry',1,$1,0,'test',$2,'infrastructure',now())`, failure, uuid.NewString())
	exec(`UPDATE workflow_runs SET cancelled_at=now() WHERE id=$1`, failure)
	got := history(anchor, 3)
	if len(got) != 3 {
		t.Fatalf("expected three samples, got %d", len(got))
	}
	for i, want := range [][2]string{{anchor, lateFinish}, {recorded, earlyFinish}, {failure, earlyFinish}} {
		if got[i].Current.RunID != want[0] || got[i].Baseline == nil || got[i].Baseline.RunID != want[1] {
			t.Fatalf("pair %d: %+v", i, got[i])
		}
	}
	current := got[0].Current
	if current.Statuses["test"] != "succeeded" || len(current.Estimate.Stages) != 1 || current.Signature != "test" ||
		len(current.Attempts) != 1 || current.Attempts[0].Usage == nil || current.Attempts[0].Usage.CommandMS != 1200 ||
		got[1].Current.GateResult == nil || got[1].Current.GateResult.Outcome != "failed" || !got[2].Cancelled || len(got[2].Current.Retries) != 1 {
		t.Fatalf("lost gate evidence: %+v", got)
	}
	// Removing a recorded baseline must not silently select a different success.
	exec(`DELETE FROM sandbox_pipeline_plans WHERE run_id=$1`, earlyFinish)
	if sample := history(recorded, 1)[0]; sample.Baseline != nil || sample.Current.GateResult.BaselineRunID != earlyFinish {
		t.Fatal("substituted a different baseline")
	}
	exec(`UPDATE workflow_steps SET output='{"regression_gate":{"outcome":"not_evaluated","reason":"no_baseline"}}' WHERE run_id=$1`, anchor)
	if history(anchor, 1)[0].Baseline != nil {
		t.Fatal("changed a recorded no-baseline decision")
	}
	for _, tc := range []struct{ owner, run string }{{other, anchor}, {account, uuid.NewString()}} {
		if _, err := s.SandboxPipelineGateHistory(ctx, tc.owner, tc.run, 20); !errors.Is(err, agents.ErrNotFound) {
			t.Fatalf("expected hidden anchor, got %v", err)
		}
	}
}
