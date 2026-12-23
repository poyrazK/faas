//go:build !no_pg

package state_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Exercise the real triggers and both delivery paths, including the
// supersession CTE and a budget rejection before plan creation.
func TestPgSandboxPipelineNotifications(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(db.MigrateUp(ctx, pool))
	s := state.NewPgStore(pool)
	acct, err := s.CreateAccount(ctx, "pipeline-events@example.com", api.PlanPro)
	check(err)
	app, err := s.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "pipeline-events", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60})
	check(err)
	_, _, err = s.UpsertEventSubscription(ctx, acct.ID, app.ID, api.SandboxEventSource, "sandbox.*", json.RawMessage(`{}`))
	check(err)
	types := []string{api.SandboxEventPipelineFinished, api.SandboxEventPipelineSuperseded, api.SandboxEventStageRetryScheduled, api.SandboxEventPipelineBudgetExceeded}
	limits, _ := api.LimitsFor(api.PlanPro)
	hook, err := s.CreateAccountReleaseWebhookIfUnderQuota(ctx, state.AppWebhook{AccountID: acct.ID, TargetURL: "https://example.com/events", SecretSealed: []byte("sealed"), Enabled: true, EventFilter: types}, limits)
	check(err)
	exec := func(query string, args ...any) { t.Helper(); _, err := pool.Exec(ctx, query, args...); check(err) }
	newRun := func(locked bool) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO workflow_runs(id,app_id,workflow_name,status,definition_snapshot,input)
			VALUES($1,$2,'ci','running','{"name":"ci","steps":[{"name":"test","sandbox":{"definition":"test"}}]}','{"private":"do-not-forward"}')`, id, app.ID)
		if locked {
			exec(`INSERT INTO sandbox_pipeline_plans(run_id,account_id,app_id,workflow_name,plan)
			VALUES ($1,$2,$3,'ci','{"check":{"stages":[{"name":"test","ram_mb":512,"timeout_seconds":10}]}}')`, id, acct.ID, app.ID)
		}
		return id
	}
	fail := func(id, code string) {
		exec(`INSERT INTO workflow_steps(run_id,step_name,status,output,error,finished_at) VALUES($1,'test','failed',
			jsonb_build_object('error_code',$2::text,'diagnostic',jsonb_build_object('category','timeout'),'outputs','do-not-forward'),'do-not-forward',now())`, id, code)
		exec(`UPDATE workflow_runs SET status='failed',finished_at=now(),last_error='do-not-forward' WHERE id=$1`, id)
		exec(`UPDATE workflow_runs SET status='failed' WHERE id=$1`, id)
	}
	run := newRun(true)
	job := uuid.NewString()
	exec(`INSERT INTO sandbox_pipeline_retries(event_name,attempt,run_id,generation,step_name,job_id,reason,retry_at,usage)
		VALUES('stage',1,$1,0,'test',$2,'sandbox_job_vm_lost',now(),'{"compute_mb_ms":70}')`, run, job)
	exec(`INSERT INTO sandbox_pipeline_attempts(run_id,generation,step_name,job_id,usage)
		VALUES($1,0,'test',$2,'{"compute_mb_ms":100}')`, run, uuid.NewString())
	fail(run, "timeout")
	budget := newRun(false)
	fail(budget, "sandbox_pipeline_budget_exceeded")
	older, newer := newRun(true), newRun(true)
	key := strings.Repeat("a", 64)
	exec(`INSERT INTO sandbox_pipeline_dispatch(run_id,branch_key,event_order,cancel_in_progress,ready_at)
		VALUES($1,$3,1,false,now()),($2,$3,2,false,now())`, older, newer, key)
	_, err = sqlc.New().SupersedeSandboxPipelines(ctx, pool, key)
	check(err)
	exec(`UPDATE workflow_runs SET status='succeeded',finished_at=now() WHERE id=$1`, newer)
	// A rollback cannot leave a delivery behind.
	id := newRun(true)
	tx, err := pool.Begin(ctx)
	check(err)
	_, err = tx.Exec(ctx, `UPDATE workflow_runs SET status='failed',finished_at=now() WHERE id=$1`, id)
	check(err)
	check(tx.Rollback(ctx))
	exec(`UPDATE workflow_runs SET status='succeeded',finished_at=now(),definition_snapshot='{"name":"ordinary","steps":[{"name":"regular"}]}' WHERE id=$1`, id)
	rows, err := pool.Query(ctx, `SELECT d.event,d.payload,o.event_id IS NOT NULL FROM app_webhook_deliveries d
		LEFT JOIN event_fanout_outbox o ON o.account_id=d.account_id AND o.event_type=d.event
		 AND o.source='gregale.sandboxes' AND o.event_id=d.source_event_id::text
		WHERE d.webhook_id=$1`, hook.ID)
	check(err)
	defer rows.Close()
	seen := map[string]int{}
	for rows.Next() {
		var event string
		var raw []byte
		var published bool
		check(rows.Scan(&event, &raw, &published))
		var data map[string]any
		check(json.Unmarshal(raw, &data))
		if !published || strings.Contains(string(raw), "do-not-forward") || data["app_id"] != app.ID {
			t.Fatalf("invalid delivery %s: %s", event, raw)
		}
		seen[event]++
		switch event {
		case api.SandboxEventPipelineFinished:
			if data["run_id"] == run && (data["compute_mb_ms"] != float64(170) || data["diagnostic_category"] != "timeout" || data["infrastructure_retries"] != float64(1) || data["failed_stage"] != "test") {
				t.Fatalf("missing receipts %s", raw)
			}
		case api.SandboxEventPipelineSuperseded:
			if data["run_id"] != older || data["superseded_by"] != newer || data["avoided_max_compute_mb_seconds"] != float64(5120) {
				t.Fatalf("wrong supersession %s", raw)
			}
		case api.SandboxEventPipelineBudgetExceeded:
			if data["run_id"] != budget || data["budget_exceeded"] != true {
				t.Fatalf("wrong budget %s", raw)
			}
		case api.SandboxEventStageRetryScheduled:
			if data["job_id"] != job || data["attempt"] != float64(1) || data["stage"] != "test" {
				t.Fatalf("wrong retry %s", raw)
			}
		default:
			t.Fatalf("unexpected event %s", event)
		}
	}
	check(rows.Err())
	for i, event := range types {
		want := 1
		if i == 0 {
			want = 4
		}
		if seen[event] != want {
			t.Fatalf("expected %d %s events, got %v", want, event, seen)
		}
	}
}
