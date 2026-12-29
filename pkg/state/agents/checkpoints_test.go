package agents_test

// adr: 20261224211500 — a run goes back to a checkpoint only when every one
// up to it is stored, and an account keeps those of its newest runs.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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
		run, lease := admit(t, s, a), uuid.NewString() //nolint:contextcheck // the shared helper admits with its own test context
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
			if err := errors.Join(reserve(runID, lease, step), s.KeepCheckpoint(ctx, account, runID, 1, step)); err != nil {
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

	if got, err := s.RunSteps(ctx, account, first.RunID); err != nil || !slices.Equal(got.Steps, []int{0, 1, 2}) || got.Stopped != "max_steps" || !got.ExpiresAt.After(time.Now()) {
		t.Errorf("steps %+v %v", got, err)
	}
	if got, err := s.RunSteps(ctx, uuid.NewString(), first.RunID); err != nil || len(got.Steps) != 0 || got.Stopped != "" {
		t.Errorf("another account read the steps: %+v %v", got, err)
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
		if err := s.DeleteCheckpoint(ctx, cp); err != nil {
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
	exec(`INSERT INTO agent_run_checkpoints (run_id, attempt, step, account_id, status, storage_key, sha256, size_bytes, created_at, expires_at)
		SELECT r.id, 1, step, r.a, 'kept', 'k', $3, 1, now() - make_interval(mins=>r.i), now() + interval '1 day'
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

// A version without checkpoints keeps the digest it had before there were
// any, or a redeploy of an unchanged agent would make a new version.
func TestVersionWithoutCheckpointsKeepsItsDigest(t *testing.T) {
	for on, want := range map[bool]bool{false: false, true: true} {
		raw, err := json.Marshal(agents.VersionSpec{Checkpoints: on})
		if err != nil || strings.Contains(string(raw), "Checkpoints") != want {
			t.Errorf("checkpoints %v: %s %v", on, raw, err)
		}
	}
}

// Going back to a step leaves the tool calls made after its model call done.
// The next attempt of a lost run has its own steps: nothing it did not take
// itself can be gone back to, and the lost one cannot touch them.
func TestRestartedRunTakesItsOwnCheckpoints(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	run := admit(t, s, agents.Admission{}).ID
	save := func(lease, digit string, attempt int, steps ...int) {
		t.Helper()
		for _, step := range steps {
			cp := agents.SavedCheckpoint{Step: step, Key: "c/" + digit, SHA256: strings.Repeat(digit, 64), Bytes: 7}
			if err := errors.Join(s.ReserveCheckpoint(ctx, account, run, lease, cp), s.KeepCheckpoint(ctx, account, run, attempt, step)); err != nil {
				t.Fatalf("step %d: %v", step, err)
			}
		}
	}
	event := func(kind, data string) {
		t.Helper()
		dbExec(t, pool, `SELECT append_agent_run_event($1::uuid, $2::uuid, $3, $4::jsonb, 1000)`, run, account, kind, data)
	}
	_, lease := startRun(t, s, "node-1")
	save(lease, "a", 1, 0, 1, 2, 3)
	slow := agents.SavedCheckpoint{Step: 4, Key: "c/a", SHA256: strings.Repeat("a", 64), Bytes: 7}
	if err := s.ReserveCheckpoint(ctx, account, run, lease, slow); err != nil {
		t.Fatal(err)
	}
	event("model_call", `{"step":1,"step_ms":1}`)
	event("tool_finished", `{"tool":"web_fetch"}`)
	if ok, err := s.RestartRun(ctx, run, lease, agents.LostTransport, api.AgentRunAttemptsMax); err != nil || !ok {
		t.Fatalf("restart %v %v", ok, err)
	}
	restartDue(t, pool)
	_, lease = startRun(t, s, "node-2")
	save(lease, "b", 2, 0, 1, 3) // its second call overlapped another
	slow.Key, slow.SHA256 = "c/b", strings.Repeat("b", 64)
	if err := s.ReserveCheckpoint(ctx, account, run, lease, slow); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepCheckpoint(ctx, account, run, 1, 4); err != nil { // the lost attempt's upload ends now
		t.Fatal(err)
	}
	dbExec(t, pool, `UPDATE agent_run_checkpoints SET expires_at=expires_at-interval '1 hour' WHERE attempt=1`)
	if due, err := s.ExpiredCheckpoints(ctx); err != nil || len(due) != 0 {
		t.Errorf("deleting objects the attempt may still write: %+v %v", due, err)
	}
	event("model_call", `{"step":1,"step_ms":1}`)
	if n, err := s.ToolCallsAfterStep(ctx, account, run, 1); err != nil || n == nil || *n != 0 {
		t.Errorf("tool calls after step 1: %v %v", n, err)
	}
	if err := s.FinishRun(ctx, account, run, lease, agents.Finish{State: agents.StateFailed}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RunSteps(ctx, account, run); err != nil || !slices.Equal(got.Steps, []int{0, 1, 3}) || time.Until(got.ExpiresAt) < time.Hour {
		t.Errorf("steps %+v %v", got, err)
	}
	var mine int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_checkpoints WHERE run_id=$1 AND sha256=repeat('b', 64)`, run).Scan(&mine); err != nil || mine != 4 {
		t.Errorf("%d steps of the last attempt %v", mine, err)
	}
	if due, err := s.ExpiredCheckpoints(ctx); err != nil || len(due) != 5 || due[0].Attempt != 1 {
		t.Errorf("the lost attempt's steps: %+v %v", due, err)
	}
}

func TestToolCallsAfterStep(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	account, run := timelineRun(t, pool, s, "pro")
	event := func(kind, data string) {
		t.Helper()
		time.Sleep(20 * time.Millisecond) // else a 1 ms checkpoint overlaps the event before it
		if _, err := pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, $3, $4::jsonb, 1000)`, run, account, kind, data); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want map[int]int64) {
		t.Helper()
		for step, calls := range want {
			got, err := s.ToolCallsAfterStep(ctx, account, run, step)
			if err != nil || (got == nil) != (calls < 0) || got != nil && *got != calls {
				t.Errorf("after step %d: %v %v, want %d", step, got, err, calls)
			}
		}
	}
	event("model_call", `{}`) // a run without checkpoints has no numbers
	event("tool_finished", `{}`)
	check(map[int]int64{0: 1, 1: -1})
	event("model_call", `{"step":1,"step_ms":1}`)
	event("tool_started", `{}`)
	event("tool_finished", `{}`)
	event("model_call", `{"step":3,"step_ms":1}`) // call 2 never got an answer
	event("tool_finished", `{}`)
	check(map[int]int64{0: 3, 1: 2, 2: -1, 3: 1, 4: -1})
	// Step 4 was held or open while a subagent took step 5 and finished two calls.
	time.Sleep(500 * time.Millisecond)
	event("tool_finished", `{}`)
	event("model_call", `{"step":5,"step_ms":1}`)
	event("tool_finished", `{}`)
	event("model_call", `{"step":4,"step_ms":400}`)
	event("model_call", `{"step":6}`) // without its time nobody can say
	check(map[int]int64{0: 5, 1: 4, 3: 3, 4: 2, 6: -1})
	if got, err := s.ToolCallsAfterStep(ctx, uuid.NewString(), run, 1); err != nil || got != nil {
		t.Errorf("another account counted %v %v", got, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_run_timelines SET dropped=1 WHERE run_id=$1`, run); err != nil {
		t.Fatal(err)
	}
	check(map[int]int64{1: -1})
}
