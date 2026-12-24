package agents_test

// adr: 20261224190000 — a run goes back to a checkpoint only when every one
// up to it is stored, and an account keeps those of its newest runs.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestRunCheckpoints(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	account, digest, prompt := uuid.NewString(), strings.Repeat("ab", 32), "again"
	exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'hobby')`, account)
	version := spec()
	version.KeepWorkspace, version.Checkpoints = true, true
	if _, v, err := s.CreateAgent(ctx, account, "triage", "", version, 10); err != nil || !v.Checkpoints {
		t.Fatalf("version %+v %v", v, err)
	}
	start := func(from string, step *int) (agents.Claim, string) {
		t.Helper()
		a := agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy, ContinueFrom: from, FromStep: step, Prompt: &prompt}
		run, lease := admit(t, s, a), uuid.NewString()
		claim, found, err := s.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 50 })
		if err != nil || !found || !claim.Checkpoints || claim.RunID != run.ID {
			t.Fatalf("claim %+v %v %v", claim, found, err)
		}
		if err := s.MarkRunning(ctx, run.ID, lease, "agents-1", "agent-"+run.ID, 1000); err != nil {
			t.Fatal(err)
		}
		return claim, lease
	}
	reserve := func(runID, lease string, step int) error {
		return s.ReserveCheckpoint(ctx, account, runID, lease, agents.SavedCheckpoint{Step: step, Key: "c/" + runID, SHA256: digest, Bytes: 7, Session: true})
	}
	keep := func(runID, lease string, steps ...int) {
		t.Helper()
		for _, step := range steps {
			if err := errors.Join(reserve(runID, lease, step), s.KeepCheckpoint(ctx, account, runID, step)); err != nil {
				t.Fatal(err)
			}
		}
	}
	finish := func(runID, lease string) {
		t.Helper()
		if err := s.FinishRun(ctx, account, runID, lease, agents.Finish{State: agents.StateFailed,
			Workspace: &agents.SavedWorkspace{Reason: "too_large", CheckpointsStopped: "max_steps"}}); err != nil {
			t.Fatal(err)
		}
	}
	try := func(from string, step int) error {
		_, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy, ContinueFrom: from, FromStep: &step, Prompt: &prompt})
		return err
	}

	first, lease := start("", nil)
	if err := reserve(first.RunID, uuid.NewString(), 0); !errors.Is(err, agents.ErrLeaseLost) {
		t.Errorf("reserved without the lease: %v", err)
	}
	keep(first.RunID, lease, 0, 1, 2)
	if err := reserve(first.RunID, lease, 4); err != nil { // its upload is cut short
		t.Fatal(err)
	}
	if err := try(first.RunID, 1); !errors.Is(err, agents.ErrNotFinished) {
		t.Errorf("rewound an unfinished run: %v", err)
	}
	finish(first.RunID, lease)
	for _, step := range []int{-1, 3, 4, 1 << 40} {
		if err := try(first.RunID, step); !errors.Is(err, agents.ErrCheckpointUnavailable) {
			t.Errorf("step %d: %v", step, err)
		}
	}
	var stopped string
	var expiries int
	if err := pool.QueryRow(ctx, `SELECT w.checkpoints_stopped, (SELECT count(DISTINCT expires_at) FROM agent_run_checkpoints WHERE run_id=w.run_id)
		FROM agent_run_workspaces w WHERE run_id=$1`, first.RunID).Scan(&stopped, &expiries); err != nil || stopped != "max_steps" || expiries != 1 {
		t.Errorf("stopped %q, %d expiries: %v", stopped, expiries, err)
	}

	// No answer had been given at step 1, so there is no conversation yet.
	for step, session := range map[int]bool{1: false, 2: true} {
		claim, lease := start(first.RunID, &step)
		c := claim.Continue
		if c == nil || c.FromRunID != first.RunID || c.Session != session || c.Key != "" || c.Rewind == nil || c.Rewind.Step != step ||
			len(c.Rewind.Checkpoints) != step+1 || c.Rewind.Checkpoints[step] != (agents.SavedCheckpoint{Step: step, Key: "c/" + first.RunID, SHA256: digest, Bytes: 7, Session: session}) {
			t.Fatalf("step %d: %+v", step, c)
		}
		// A run that resumed a conversation has one before its first answer.
		keep(claim.RunID, lease, 0, 1)
		finish(claim.RunID, lease)
		again, lease := start(claim.RunID, new(1))
		if again.Continue.Session != session {
			t.Errorf("step 1 after step %d: session %v", step, again.Continue.Session)
		}
		finish(again.RunID, lease)
	}

	// A step's image is made once.
	if err := s.KeepRewindImage(ctx, account, first.RunID, 2, digest, 21); err == nil {
		t.Error("kept an image that was not reserved")
	}
	if err := errors.Join(s.ReserveRewindImage(ctx, account, first.RunID, 2, "i/2"), s.KeepRewindImage(ctx, account, first.RunID, 2, digest, 21)); err != nil {
		t.Fatal(err)
	}
	claim, lease := start(first.RunID, new(2))
	if c := claim.Continue; c.Key != "i/2" || c.SHA256 != digest || c.Bytes != 21 {
		t.Errorf("image %+v", c)
	}
	exec(`UPDATE agent_run_checkpoints SET expires_at=now() - interval '1 hour' WHERE run_id=$1`, first.RunID)
	if due, err := s.ExpiredCheckpoints(ctx); err != nil || len(due) != 0 {
		t.Errorf("deleting checkpoints in use: %+v %v", due, err)
	}
	finish(claim.RunID, lease)
	due, err := s.ExpiredCheckpoints(ctx)
	if err != nil || len(due) != 4 {
		t.Fatalf("due %+v %v", due, err)
	}
	images := 0
	for _, cp := range due {
		if cp.ImageKey == "i/2" && cp.Step == 2 {
			images++
		}
		if err := s.DeleteCheckpoint(ctx, cp.RunID, cp.Step); err != nil {
			t.Fatal(err)
		}
	}
	if left, err := s.ExpiredCheckpoints(ctx); err != nil || len(left) != 0 || images != 1 {
		t.Errorf("left %+v, %d images: %v", left, images, err)
	}

	// Past the plan's count the oldest run's checkpoints expire, and only
	// the account's own.
	limit := api.AgentRunWorkspacesKept[api.PlanHobby.PlanIndex()]
	exec(`DELETE FROM agent_run_checkpoints`)
	exec(`INSERT INTO agent_run_checkpoints (run_id, step, account_id, status, storage_key, sha256, size_bytes, created_at, expires_at)
		SELECT r.id, step, r.a, 'kept', 'k', $3, 1, now() - make_interval(mins=>r.i), now() + interval '1 day'
		  FROM (SELECT gen_random_uuid() AS id, a, i FROM generate_series(1, $4::int) i, unnest(ARRAY[$1::uuid, $2::uuid]) a) r, generate_series(0, 1) step`,
		account, uuid.NewString(), digest, limit)
	last, lease := start("", nil)
	keep(last.RunID, lease, 0, 1)
	var mine, theirs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE account_id=$1), count(*) FILTER (WHERE account_id<>$1)
		FROM agent_run_checkpoints WHERE expires_at > now()`, account).Scan(&mine, &theirs); err != nil || mine != 2*limit || theirs != 2*limit {
		t.Errorf("kept %d and %d rows of %d runs: %v", mine, theirs, limit, err)
	}
}
