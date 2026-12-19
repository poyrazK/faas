package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func workflowJobFixture(t *testing.T, status string) (*pgxpool.Pool, *agents.Store, agents.SandboxJobInput) {
	t.Helper()
	pool := open(t)
	run := uuid.NewString()
	if _, err := pool.Exec(t.Context(), `WITH app AS (
		INSERT INTO apps(account_id, slug) VALUES ($1, 'reviewer') RETURNING id
	) INSERT INTO workflow_runs(id, app_id, status, definition_snapshot, scheduled_for)
	SELECT $2, id, $3, '{"code":{"path":"/"}}', now() + interval '1 hour' FROM app`, account, run, status); err != nil {
		t.Fatal(err)
	}
	return pool, agents.New(pool), agents.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		WorkflowRunID: run, SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "acme/api"}, Command: []string{"npm", "test"},
	}}
}

func TestSandboxJobWorkflowDelivery(t *testing.T) {
	for _, tc := range []struct{ parent, terminal, want string }{
		{"running", "succeeded", "running"},
		{"awaiting_event", "failed", "pending"},
		{"awaiting_event", "cancelled", "pending"},
	} {
		t.Run(tc.terminal, func(t *testing.T) {
			pool, s, input := workflowJobFixture(t, tc.parent)
			ctx := t.Context()
			a := sandboxAdmission(agents.SandboxAdmission{})
			job, err := s.CreateSandboxJob(ctx, a, "check", input, time.Now().Add(time.Hour))
			if err != nil || job.View().WorkflowRunID != input.WorkflowRunID {
				t.Fatalf("admit: %+v %v", job, err)
			}
			again, err := s.CreateSandboxJob(ctx, a, "check", input, job.ExpiresAt)
			if err != nil || again.ID != job.ID {
				t.Fatalf("admission replay: %+v %v", again, err)
			}
			otherInput := input
			otherInput.WorkflowRunID = uuid.NewString()
			if _, err := s.CreateSandboxJob(ctx, a, "check", otherInput, job.ExpiresAt); !errors.Is(err, agents.ErrSandboxJobKeyReused) {
				t.Fatalf("rebound parent: %v", err)
			}
			claimed, err := s.ClaimSandboxJob(ctx)
			if err != nil || claimed.CancelRequested {
				t.Fatalf("claim: %+v %v", claimed, err)
			}
			claimed.State = tc.terminal
			if err := s.SaveSandboxJob(ctx, claimed, 0, true); err != nil {
				t.Fatal(err)
			}
			if err := s.SaveSandboxJob(ctx, claimed, 0, true); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
				t.Fatalf("stale completion: %v", err)
			}
			var count int
			err = pool.QueryRow(ctx, `SELECT count(*) FROM workflow_events e JOIN workflow_runs w ON w.id = e.run_id
				WHERE w.id=$1 AND w.status=$2 AND (w.status='running' OR w.scheduled_for <= now())
				AND e.event_name = 'sandbox.job.' || $3::text AND e.payload = jsonb_build_object('job_id',$3::text)`,
				input.WorkflowRunID, tc.want, job.ID).Scan(&count)
			if err != nil || count != 1 {
				t.Fatalf("events = %d, %v", count, err)
			}
			// Exercise the real code workflow reader, including the race where
			// the notification arrived before the SDK even registered its wait.
			if _, err := pool.Exec(ctx, `CREATE TABLE workflow_steps (run_id uuid, step_name text,
				status text, input jsonb, output jsonb, started_at timestamptz, finished_at timestamptz)`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO workflow_steps(run_id, step_name, status, input)
				VALUES ($1, 'tests.wait', 'pending', jsonb_build_object($2::text, jsonb_build_object('kind','event','event',$3::text)))`,
				input.WorkflowRunID, api.WorkflowCodeOpKey, "sandbox.job."+job.ID); err != nil {
				t.Fatal(err)
			}
			event, timedOut, _, err := state.NewPgStore(pool).ParkWorkflowCodeEvent(ctx, input.WorkflowRunID, "tests.wait", "sandbox.job."+job.ID, time.Minute)
			if err != nil || event == nil || timedOut || event.RunID != input.WorkflowRunID {
				t.Fatalf("consume job completion: %+v, timed out = %t, err = %v", event, timedOut, err)
			}
		})
	}
}

func TestSandboxJobWorkflowAtomicCompletion(t *testing.T) {
	pool, s, input := workflowJobFixture(t, "awaiting_event")
	ctx := t.Context()
	if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "check", input, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE workflow_events ADD CONSTRAINT refuse CHECK (false)"); err != nil {
		t.Fatal(err)
	}
	job.State = api.SandboxJobSucceeded
	if err := s.SaveSandboxJob(ctx, job, 0, true); err == nil {
		t.Fatal("completion committed without its event")
	}
	if _, err := pool.Exec(ctx, "ALTER TABLE workflow_events DROP CONSTRAINT refuse"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSandboxJob(ctx, job, 0, true); err != nil {
		t.Fatalf("lease or job state was not rolled back: %v", err)
	}
}

func TestSandboxJobWorkflowOwnership(t *testing.T) {
	pool, s, input := workflowJobFixture(t, "running")
	ctx := t.Context()
	for _, mutation := range []string{
		"UPDATE workflow_runs SET platform_tenant_id=gen_random_uuid()",
		"UPDATE workflow_runs SET platform_tenant_id=NULL, definition_snapshot='{}'",
		`UPDATE workflow_runs SET definition_snapshot='{"code":{}}', status='failed'`,
		"UPDATE workflow_runs SET status='running'; UPDATE apps SET account_id='22222222-2222-2222-2222-222222222222'",
		"UPDATE workflow_runs SET app_id=NULL",
	} {
		if _, err := pool.Exec(ctx, mutation); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "check", input, time.Now().Add(time.Hour)); !errors.Is(err, agents.ErrSandboxJobWorkflowUnavailable) {
			t.Fatalf("%s: %v", mutation, err)
		}
	}
	if rows, err := s.Sandboxes(ctx, account, agents.SandboxFilter{Limit: 10}); err != nil || len(rows) != 0 {
		t.Fatalf("rejected admission left %d sessions: %v", len(rows), err)
	}
}

func TestSandboxJobWorkflowArchiveLeaseStopsWithParent(t *testing.T) {
	pool, s, input := workflowJobFixture(t, "running")
	ctx := t.Context()
	if _, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "check", input, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	job, err := s.ClaimSandboxJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	job.State = api.SandboxJobSavingArchive
	if err := s.SaveSandboxJob(ctx, job, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSandboxJobLease(ctx, job.ID, job.Lease); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE workflow_runs SET status='failed'"); err != nil {
		t.Fatal(err)
	}
	if err := s.RenewSandboxJobLease(ctx, job.ID, job.Lease); !errors.Is(err, agents.ErrSandboxJobLeaseLost) {
		t.Fatalf("renewed after parent stopped: %v", err)
	}
	if err := s.ReleaseSandboxJob(ctx, job.ID, job.Lease, ""); err != nil {
		t.Fatal(err)
	}
	cancelled, err := s.ClaimSandboxJob(ctx)
	if err != nil || !cancelled.CancelRequested {
		t.Fatalf("archive was not cancelled: %+v %v", cancelled, err)
	}
}

func TestSandboxJobWorkflowStopsWithoutApp(t *testing.T) {
	for _, status := range []string{"failed", "succeeded", "dead", "deleted"} {
		t.Run(status, func(t *testing.T) {
			pool, s, input := workflowJobFixture(t, "running")
			ctx := t.Context()
			job, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{}), "check", input, time.Now().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			if status == "deleted" {
				_, err = pool.Exec(ctx, "DELETE FROM workflow_runs")
			} else {
				_, err = pool.Exec(ctx, "UPDATE workflow_runs SET status=$1", status)
			}
			if err != nil {
				t.Fatal(err)
			}
			claimed, err := s.ClaimSandboxJobWithoutArchiving(ctx)
			if err != nil || !claimed.CancelRequested || claimed.ID != job.ID || claimed.Lease == "" {
				t.Fatalf("orphaned claim: %+v %v", claimed, err)
			}
			claimed.State = api.SandboxJobCancelled
			if err := s.SaveSandboxJob(ctx, claimed, 0, true); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM workflow_events").Scan(&count); err != nil || count != 0 {
				t.Fatalf("signalled a stopped workflow: %d %v", count, err)
			}
		})
	}
}
