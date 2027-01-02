package agents_test

// adr: 20261224110000 — a run whose machine was lost starts again as its
// next attempt only while it has not acted outside its VM, has an attempt
// left and was not cancelled; nothing of the lost attempt leaks into the next.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// startRun claims the oldest queued run and marks it running on node.
func startRun(t *testing.T, s *agents.Store, node string) (agents.Claim, string) {
	t.Helper()
	ctx := context.Background()
	lease := uuid.NewString()
	claim, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, maxLive(50))
	if err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	if err := s.MarkRunning(ctx, claim.RunID, lease, node, "agent-"+claim.RunID, 1000); err != nil {
		t.Fatal(err)
	}
	return claim, lease
}

func dbExec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// restartDue ends a restarted run's wait for its next start.
func restartDue(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	dbExec(t, pool, `UPDATE agent_runs SET updated_at=now()-make_interval(secs=>$1) WHERE state='queued' AND attempt>1`, api.AgentRunRestartDelaySec)
}

func TestRestartRunOnlyWhileNothingActed(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const inWorkflow = `trigger='workflow', workflow_run_id=gen_random_uuid(), workflow_step='review', workflow_event='workflow.agent.'||gen_random_uuid(), workflow_wait_until=`
	const ledger = `INSERT INTO agent_run_capability_summaries (run_id, account_id, tool_calls, safe_tool_calls, acted_at) VALUES ($1, $2, $3, $4, $5)`
	for _, tc := range []struct {
		name     string
		calls    []any // tool_calls, safe_tool_calls, acted_at; nil: no row
		cancel   bool
		change   string // run fields to set before the loss
		attempts int
		want     bool
	}{
		{name: "no calls", attempts: 2, want: true},
		{name: "only calls that read", calls: []any{3, 3, nil}, attempts: 2, want: true},
		{name: "one call acted", calls: []any{3, 2, nil}, attempts: 2},
		{name: "an older outboundd counted the calls", calls: []any{1, 0, nil}, attempts: 2},
		{name: "a model call acted", calls: []any{0, 0, time.Now()}, attempts: 2},
		{name: "cancelled", cancel: true, attempts: 2},
		{name: "restarts off", attempts: 1},
		{name: "the whole timeout used", change: `running_at=now()-make_interval(secs=>timeout_sec+1)`, attempts: 2},
		{name: "timeout used, but approvals may extend it", change: `running_at=now()-make_interval(secs=>timeout_sec+1), deadline_credit_max_sec=60`,
			attempts: 2, want: true},
		{name: "a workflow step with room", change: inWorkflow + `now()+make_interval(secs=>timeout_sec+60)`, attempts: 2, want: true},
		{name: "a workflow step without room", change: inWorkflow + `now()+make_interval(secs=>timeout_sec)`, attempts: 2},
		{name: "a workflow step of an older schedd", change: inWorkflow + `NULL`, attempts: 2},
	} {
		// Both ways a run is lost follow the same rule.
		for _, byLease := range []bool{false, true} {
			run := admit(t, s, agents.Admission{})
			_, lease := startRun(t, s, "node-1")
			if tc.calls != nil {
				dbExec(t, pool, ledger, append([]any{run.ID, account}, tc.calls...)...)
			}
			if tc.change != "" {
				dbExec(t, pool, `UPDATE agent_runs SET `+tc.change+` WHERE id=$1`, run.ID)
			}
			if tc.cancel {
				if _, err := s.CancelRun(ctx, account, run.ID); err != nil {
					t.Fatal(err)
				}
			}
			wantState := agents.StateRunning // RestartRun leaves the refusal to its caller
			if byLease {
				wantState = agents.StateFailed
				dbExec(t, pool, `UPDATE agent_runs SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, run.ID)
				got, err := s.ExpireLeases(ctx, tc.attempts)
				if err != nil || (got.Restarted == 1) != tc.want || got.Restarted+got.Failed != 1 {
					t.Fatalf("%s: expired %+v %v", tc.name, got, err)
				}
			} else if ok, err := s.RestartRun(ctx, run.ID, lease, agents.LostTransport, tc.attempts); err != nil || ok != tc.want {
				t.Fatalf("%s: restarted %v %v", tc.name, ok, err)
			}
			if tc.want {
				wantState = agents.StateQueued
			}
			if got, err := s.Run(ctx, account, run.ID); err != nil || got.State != wantState || (got.Attempt == 2) != tc.want {
				t.Fatalf("%s: run %+v %v", tc.name, got, err)
			}
			dbExec(t, pool, `DELETE FROM agent_runs WHERE id=$1`, run.ID)
		}
	}
}

func TestRestartedRunStartsClean(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	run := admit(t, s, agents.Admission{})
	first, lease := startRun(t, s, "node-1")
	if first.LostNodeID != "" || first.Attempt != 1 {
		t.Fatalf("first claim %+v", first)
	}
	if err := s.RecordBoot(ctx, run.ID, lease, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordUsage(ctx, run.ID, lease, agents.Usage{Method: 1, PeakPrivateMB: 100}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveWorkspace(ctx, account, run.ID, lease, "k/"+run.ID); err != nil {
		t.Fatal(err)
	}
	dbExec(t, pool, `INSERT INTO agent_run_approvals (run_id, account_id, tool, arguments_sha256, expires_at)
		VALUES ($1, $2, 'web_fetch', repeat('a', 64), now()+interval '5 minutes')`, run.ID, account)
	dbExec(t, pool, `INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, refused_at, model_error_outcome, model_error_message)
		VALUES ($1, $2, 7, now(), 'model_refused', 'why')`, run.ID, account)

	if _, err := s.RestartRun(ctx, run.ID, uuid.NewString(), agents.LostTransport, api.AgentRunAttemptsMax); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("restarted without the lease: %v", err)
	}
	if ok, err := s.RestartRun(ctx, run.ID, lease, agents.LostTransport, api.AgentRunAttemptsMax); err != nil || !ok {
		t.Fatalf("restart %v %v", ok, err)
	}
	if ok, err := s.RestartRun(ctx, run.ID, lease, agents.LostTransport, api.AgentRunAttemptsMax); !errors.Is(err, agents.ErrLeaseLost) || ok {
		t.Fatalf("restarted twice: %v %v", ok, err)
	}
	var kept bool
	if err := pool.QueryRow(ctx, `SELECT spent_millicents = 7 AND refused_at IS NULL AND model_error_outcome IS NULL AND model_error_message IS NULL
		FROM agent_run_ai_spend WHERE run_id=$1`, run.ID).Scan(&kept); err != nil || !kept {
		t.Fatalf("the next attempt starts with the lost one's failed call, or without its spend: %v", err)
	}
	got, err := s.Run(ctx, account, run.ID)
	if err != nil || got.State != agents.StateQueued || got.StartedAt != nil || got.RunningAt != nil || !got.QueuedAt.Equal(run.QueuedAt) {
		t.Fatalf("restarted run %+v %v", got, err)
	}
	var open int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_approvals WHERE run_id=$1 AND released_at IS NULL`, run.ID).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d approvals of the lost attempt stay open: %v", open, err)
	}

	if _, found, err := s.ClaimRun(ctx, "agentd-1", uuid.NewString(), time.Minute, maxLive(50)); err != nil || found {
		t.Fatalf("a restarted run did not wait: %v %v", found, err)
	}
	restartDue(t, pool)
	second, lease := startRun(t, s, "node-2")
	if second.RunID != run.ID || second.Attempt != 2 || second.LostNodeID != "node-1" {
		t.Fatalf("second claim %+v", second)
	}
	if credit, err := s.RunApprovalCredit(ctx, run.ID, lease); err != nil || credit != 0 {
		t.Fatalf("the lost attempt's approval wait gave %v credit: %v", credit, err)
	}
	if err := s.RecordUsage(ctx, run.ID, lease, agents.Usage{Method: 1, PeakPrivateMB: 200}); err != nil {
		t.Fatal(err)
	}
	if usage, _, err := s.Usage(ctx, account, run.ID); err != nil || usage.PeakPrivateMB != 200 {
		t.Fatalf("usage %+v %v", usage, err)
	}
	if err := s.ReserveWorkspace(ctx, account, run.ID, lease, "k/"+run.ID); err != nil {
		t.Fatalf("the second attempt cannot keep its workspace: %v", err)
	}

	// The last attempt fails like any lost run, and only then is the run over.
	if ok, err := s.RestartRun(ctx, run.ID, lease, agents.LostTransport, api.AgentRunAttemptsMax); err != nil || ok {
		t.Fatalf("a third attempt: %v %v", ok, err)
	}
	if err := s.FinishRun(ctx, account, run.ID, lease, agents.Finish{State: agents.StateFailed, OutcomeCode: agents.LostTransport}); err != nil {
		t.Fatal(err)
	}
	page, err := s.RunEvents(ctx, account, run.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"state:queued", "state:starting", "state:running", "boot:", "state:queued", "state:starting", "state:running", "state:failed"}
	if got := eventStates(t, page.Items); !slices.Equal(got, want) {
		t.Fatalf("timeline %v, want %v", got, want)
	}
	var restart, starting struct {
		Attempt int    `json:"attempt"`
		Reason  string `json:"reason"`
	}
	if json.Unmarshal(page.Items[4].Data, &restart) != nil || restart.Attempt != 2 || restart.Reason != agents.LostTransport ||
		json.Unmarshal(page.Items[5].Data, &starting) != nil || starting.Attempt != 2 {
		t.Fatalf("restart events %s %s", page.Items[4].Data, page.Items[5].Data)
	}
}

// A session the lost attempt opened ends although the run runs again, and
// does not count against the new attempt's sessions.
func TestRestartClosesTheLostAttemptsSessions(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	run := admit(t, s, agents.Admission{})
	open := func(lease, callID string) (agents.Sandbox, error) {
		sb, _, err := s.CreateRunActionSession(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, NetworkMode: "web"}), "navigate",
			agents.SandboxActionArgs{URL: "https://example.com/", MaxChars: 4000},
			agents.RunToolCall{Run: agents.RunCaller{AccountID: account, RunID: run.ID, LeaseToken: lease, AgentID: run.AgentID,
				AgentVersion: run.AgentVersion}, CallID: callID, Tool: "gregale_browser"}, 1)
		return sb, err
	}
	_, lease := startRun(t, s, "node-1")
	old, err := open(lease, "call-1")
	if err != nil {
		t.Fatal(err)
	}
	dbExec(t, pool, `UPDATE sandbox_sessions SET state='ready' WHERE id=$1`, old.ID)
	if ok, err := s.RestartRun(ctx, run.ID, lease, agents.LostTransport, 2); err != nil || !ok {
		t.Fatalf("restart %v %v", ok, err)
	}
	restartDue(t, pool)
	_, lease = startRun(t, s, "node-2")
	fresh, err := open(lease, "call-2")
	if err != nil {
		t.Fatalf("the lost attempt's session counts against the new one: %v", err)
	}
	dbExec(t, pool, `UPDATE sandbox_sessions SET state='ready' WHERE id=$1`, fresh.ID)
	if _, _, err := s.CloseEndedRunSandboxSessions(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{old.ID: true, fresh.ID: false} {
		var closing bool
		if err := pool.QueryRow(ctx, `SELECT close_requested_at IS NOT NULL FROM sandbox_sessions WHERE id=$1`, id).Scan(&closing); err != nil || closing != want {
			t.Errorf("session %s asked to close: %v %v, want %v", id, closing, err, want)
		}
	}
}

// Model calls of the lost attempt do not prove the next one left a
// conversation to resume.
func TestRestartedRunsSessionNeedsItsOwnModelCall(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	for _, called := range []bool{false, true} {
		run := admit(t, s, agents.Admission{})
		_, lease := startRun(t, s, "node-1")
		dbExec(t, pool, `INSERT INTO agent_run_ai_spend (run_id, account_id, calls, updated_at) VALUES ($1, $2, 3, now())`, run.ID, account)
		if ok, err := s.RestartRun(ctx, run.ID, lease, agents.LostTransport, 2); err != nil || !ok {
			t.Fatalf("restart %v %v", ok, err)
		}
		restartDue(t, pool)
		_, lease = startRun(t, s, "node-2")
		if called {
			dbExec(t, pool, `UPDATE agent_run_ai_spend SET calls=calls+1, updated_at=now() WHERE run_id=$1`, run.ID)
		}
		if err := s.ReserveWorkspace(ctx, account, run.ID, lease, "k/"+run.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(ctx, account, run.ID, lease, agents.Finish{State: agents.StateFailed, OutcomeCode: "harness_failed",
			Workspace: &agents.SavedWorkspace{SHA256: strings.Repeat("a", 64), Bytes: 10, Session: true}}); err != nil {
			t.Fatal(err)
		}
		var session bool
		if err := pool.QueryRow(ctx, `SELECT has_session FROM agent_run_workspaces WHERE run_id=$1`, run.ID).Scan(&session); err != nil || session != called {
			t.Errorf("model called in the second attempt %v: has_session %v, %v", called, session, err)
		}
	}
}

// A conversation's turn that restarts drops the live text of its lost
// attempt, holds back the next turn, and still gets one reply.
func TestRestartedConversationTurn(t *testing.T) {
	c := openConversations(t)
	conv := c.start("first")
	lost := c.claim()
	c.send(conv.ID, "second")
	c.exec(`INSERT INTO agent_conversation_drafts (run_id, call_id, content) VALUES ($1, gen_random_uuid(), 'half an ans')`, lost.RunID)
	if ok, err := c.s.RestartRun(c.ctx, lost.RunID, lost.LeaseToken, agents.LostTransport, api.AgentRunAttemptsMax); err != nil || !ok {
		t.Fatalf("restart %v %v", ok, err)
	}
	if n := c.count(`SELECT count(*) FROM agent_conversation_drafts WHERE run_id=$1`, lost.RunID); n != 0 {
		t.Fatalf("%d drafts left", n)
	}
	if err := c.s.AdvanceConversations(c.ctx); err != nil {
		t.Fatal(err)
	}
	if got := c.transcript(conv.ID); got != "user:first:queued user:second:" {
		t.Fatalf("after the restart: %s", got)
	}
	restartDue(t, c.pool)
	again := c.claim()
	if again.RunID != lost.RunID || again.Attempt != 2 || again.ConversationID != conv.ID {
		t.Fatalf("second attempt %+v", again)
	}
	c.end(again, agents.StateSucceeded, "answer", true)
	if got := c.transcript(conv.ID); got != "user:first:succeeded user:second:queued assistant:answer:succeeded" {
		t.Fatalf("after the reply: %s", got)
	}
}
