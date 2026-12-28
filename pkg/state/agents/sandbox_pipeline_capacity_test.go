package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPipelineCapacity(t *testing.T) {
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
	peek := func(owner string) api.SandboxPipelineCapacity {
		t.Helper()
		c, err := s.SandboxPipelineCapacity(ctx, owner)
		check(err)
		return c
	}
	c := peek(account)
	if c.Pressure != "available" || c.ConcurrentLimit != api.AgentRunConcurrentPerAccount[api.PlanPro.PlanIndex()] || c.EstimatedWaitSeconds != nil {
		t.Fatalf("empty queue %+v", c)
	}
	for i := 0; i < 3; i++ {
		sb := admitSandbox(t, s, agents.SandboxAdmission{})
		exec(`UPDATE sandbox_sessions SET state='closed',node_id='node',created_at=now()-interval '10 seconds',closed_at=now() WHERE id=$1`, sb.ID)
	}
	for i := 0; i < c.ConcurrentLimit; i++ {
		admitSandbox(t, s, agents.SandboxAdmission{QueuedMax: 100})
	}
	if c = peek(account); c.Pressure != "backlog" || c.Queued != c.ConcurrentLimit || c.EstimatedWaitSeconds == nil || *c.EstimatedWaitSeconds != 10 {
		t.Fatalf("backlog %+v", c)
	}
	if c := peek(other); c.Queued != 0 || c.EstimatedWaitSeconds != nil || c.Pressure != "available" {
		t.Fatal("cross-account pressure")
	}
	stage := agents.SandboxWorkflowStage{AppID: uuid.NewString(), AccountID: account, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1},
		SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "verify"}}
	exec(`INSERT INTO apps(id,account_id,slug) VALUES ($1,$2,'capacity')`, stage.AppID, account)
	exec(`INSERT INTO workflow_runs(id,app_id,status,workflow_name) VALUES ($1,$2,'running','ci')`, stage.RunID, stage.AppID)
	check(s.EnqueueSandboxWorkflowStage(ctx, stage))
	_, err := s.LockSandboxPipelinePlan(ctx, stage, &agents.SandboxPipelinePlan{Check: api.SandboxPipelineCheck{
		Stages: []api.SandboxPipelineStage{{Name: "verify", RAMMB: 1024, TimeoutSeconds: 30}},
	}})
	check(err)
	read := func() agents.SandboxPipelineReport {
		t.Helper()
		reports, err := s.SandboxPipelineReports(ctx, account, stage.RunID)
		check(err)
		return reports[0]
	}
	submit := func() error {
		req := agents.SandboxJobInput{WorkflowStage: &stage.SandboxJobStageLink, CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"test"}, TimeoutSeconds: 30}}
		_, err := s.CreateSandboxJob(ctx, sandboxAdmission(agents.SandboxAdmission{QueuedMax: 100}), stage.Key(), req, time.Now().Add(time.Hour))
		return err
	}
	if err = submit(); !errors.Is(err, agents.ErrSandboxPipelineWaiting) {
		t.Fatalf("blocked stage: %v", err)
	}
	daily, err := s.SandboxPipelineDailyUsage(ctx, account, stage.AppID, "ci", nil)
	check(err)
	if daily.App.Runs != 0 || daily.App.ReservedComputeMBMillis != 0 {
		t.Fatalf("capacity wait consumed allowance %+v", daily)
	}
	r := read()
	if r.CapacityWait == nil || r.CapacityWait.Reason != "backlog" || r.CapacityWait.Rechecks != 1 || !r.CapacityWait.NextCheckAt.After(r.CapacityWait.Since) ||
		len(r.Attempts) != 0 || len(r.Retries) != 0 || peek(account).WaitingStages != 1 || peek(account).Queued != c.Queued {
		t.Fatalf("wait with side effects %+v", r)
	}
	if _, err = s.ClaimSandboxWorkflowStage(ctx); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("claimed before capacity recheck %v", err)
	}
	exec(`UPDATE sandbox_sessions SET state='ready' WHERE account_id=$1 AND state='queued'`, account)
	if c = peek(account); c.Pressure != "concurrency_limit" || c.Live != c.ConcurrentLimit {
		t.Fatalf("live limit %+v", c)
	}
	exec(`UPDATE sandbox_workflow_stages SET next_at=now() WHERE event_name=$1`, stage.EventName())
	_, err = s.ClaimSandboxWorkflowStage(ctx)
	check(err)
	if err = submit(); !errors.Is(err, agents.ErrSandboxPipelineWaiting) {
		t.Fatal(err)
	}
	w := read().CapacityWait
	if w == nil || w.Rechecks != 2 || !w.Since.Equal(r.CapacityWait.Since) || w.Reason != "concurrency_limit" {
		t.Fatalf("lost wait %+v", w)
	}
	exec(`UPDATE sandbox_sessions SET state='closed',closed_at=now() WHERE account_id=$1 AND state='ready'`, account)
	exec(`UPDATE sandbox_workflow_stages SET next_at=now() WHERE event_name=$1`, stage.EventName())
	_, err = s.ClaimSandboxWorkflowStage(ctx)
	check(err)
	check(submit())
	check(submit())
	if r = read(); r.CapacityWait != nil || len(r.Attempts) != 1 || peek(account).Queued != 1 {
		t.Fatalf("bad admission after release %+v", r)
	}
}

func TestSandboxPipelineAccountRotation(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	enqueue := func(owner string) agents.SandboxWorkflowStage {
		t.Helper()
		stage := agents.SandboxWorkflowStage{AppID: uuid.NewString(), AccountID: owner, Target: api.WorkflowSandboxStep{Definition: "test", Revision: 1},
			SandboxJobStageLink: agents.SandboxJobStageLink{RunID: uuid.NewString(), StepName: "test"}}
		if _, err := pool.Exec(ctx, `INSERT INTO apps(id,account_id,slug) VALUES($1,$2,$3)`, stage.AppID, owner, stage.AppID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO workflow_runs(id,app_id,status) VALUES($1,$2,'running')`, stage.RunID, stage.AppID); err != nil {
			t.Fatal(err)
		}
		if err := s.EnqueueSandboxWorkflowStage(ctx, stage); err != nil {
			t.Fatal(err)
		}
		return stage
	}
	first, second, third := enqueue(account), enqueue(account), enqueue(other)
	for _, want := range []agents.SandboxWorkflowStage{first, third, second} {
		got, err := s.ClaimSandboxWorkflowStage(ctx)
		if err != nil || got.RunID != want.RunID {
			t.Fatalf("expected %s, got %s: %v", want.RunID, got.RunID, err)
		}
	}
}

func TestSandboxAccountRotation(t *testing.T) {
	ctx := t.Context()
	s := agents.New(open(t))
	first := admitSandbox(t, s, agents.SandboxAdmission{})
	second := admitSandbox(t, s, agents.SandboxAdmission{})
	third := admitSandbox(t, s, agents.SandboxAdmission{AccountID: other})
	for _, want := range []agents.Sandbox{first, third, second} {
		claim, ok, err := s.ClaimSandbox(ctx, "agentd", uuid.NewString(), time.Minute, func(string) int { return 5 })
		if err != nil || !ok || claim.ID != want.ID {
			t.Fatalf("want %s, got %s, %v", want.ID, claim.ID, err)
		}
	}
}

// A replica claiming one account (holding its advisory lock) must not hide
// other accounts' heads from another replica.
func TestSandboxClaimPastBusyAccount(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	admitSandbox(t, s, agents.SandboxAdmission{})
	other := admitSandbox(t, s, agents.SandboxAdmission{AccountID: other})
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('agent-runs:' || $1::text, 0))`, account); err != nil {
		t.Fatal(err)
	}
	claim, ok, err := s.ClaimSandbox(ctx, "agentd", uuid.NewString(), time.Minute, func(string) int { return 5 })
	if err != nil || !ok || claim.ID != other.ID {
		t.Fatalf("want %s from the idle account, got %s (found %v): %v", other.ID, claim.ID, ok, err)
	}
}

// A newer session never starts ahead of its account's older one, even while
// another transaction holds the older one's row.
func TestSandboxClaimKeepsAccountFIFO(t *testing.T) {
	ctx := t.Context()
	pool := open(t)
	s := agents.New(pool)
	first := admitSandbox(t, s, agents.SandboxAdmission{})
	second := admitSandbox(t, s, agents.SandboxAdmission{})
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM sandbox_sessions WHERE id=$1 FOR UPDATE`, first.ID); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, time.Second)
	claim, ok, _ := s.ClaimSandbox(short, "agentd", uuid.NewString(), time.Minute, func(string) int { return 5 })
	cancel()
	if ok && claim.ID == second.ID {
		t.Fatalf("%s started ahead of the older %s", second.ID, first.ID)
	}
	_ = tx.Rollback(ctx)
	// The timed-out claim's backend may hold the account's lock a little
	// longer, and a claim skips a locked account: claim until one is found.
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		claim, ok, err = s.ClaimSandbox(ctx, "agentd", uuid.NewString(), time.Minute, func(string) int { return 5 })
		if err != nil || ok || time.Now().After(deadline) {
			break
		}
	}
	if err != nil || !ok || claim.ID != first.ID {
		t.Fatalf("want the older %s first, got %s (found %v): %v", first.ID, claim.ID, ok, err)
	}
}

// ADR-20261226180000: live runs and sessions share the plan's memory. The
// oldest item waits for room and smaller ones behind it do not pass it.
func TestAccountMemoryLimit(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := t.Context()
	limit := api.AgentRunMemoryMBPerAccount[api.PlanPro.PlanIndex()]
	claim := func() (string, bool) {
		t.Helper()
		c, found, err := s.ClaimSandbox(ctx, "agentd", uuid.NewString(), ttl, maxLive(100))
		if err != nil {
			t.Fatal(err)
		}
		return c.ID, found
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	first := admitSandbox(t, s, agents.SandboxAdmission{RAMMB: 8192})
	second := admitSandbox(t, s, agents.SandboxAdmission{RAMMB: 8192})
	large := admitSandbox(t, s, agents.SandboxAdmission{RAMMB: 8192})
	small := admitSandbox(t, s, agents.SandboxAdmission{RAMMB: 512})
	theirs := admitSandbox(t, s, agents.SandboxAdmission{AccountID: other, RAMMB: 8192})
	run := admit(t, s, agents.Admission{})
	exec(`UPDATE sandbox_sessions SET created_at=now()-interval '1 minute' WHERE id=$1`, first.ID)

	got := map[string]bool{}
	for range 3 {
		id, found := claim()
		if !found {
			t.Fatal("a session that fits was not claimed")
		}
		got[id] = true
	}
	if !got[first.ID] || !got[second.ID] || !got[theirs.ID] {
		t.Fatalf("claimed %v, want the first two and the other account's", got)
	}
	if id, found := claim(); found {
		t.Fatalf("claimed %s past %d MB", id, limit)
	}
	// 16 GB live leaves 4 GB: the run fits and counts the size it boots with.
	if c, found, err := s.ClaimRun(ctx, "agentd", "tok", ttl, maxLive(100)); err != nil || !found || c.RunID != run.ID {
		t.Fatalf("a run that fits was not claimed: %v %v", found, err)
	}
	runMB := agents.RunRAMMB(0, "codex", api.PlanPro)
	c, err := s.SandboxPipelineCapacity(ctx, account)
	if err != nil || c.MemoryMB != 2*8192+runMB || c.MemoryLimitMB != limit || c.Pressure == "memory_limit" {
		t.Fatalf("capacity %+v %v", c, err)
	}
	for _, tt := range []struct {
		ramMB int
		full  bool
	}{{512, false}, {8192, true}} {
		if full, err := s.SandboxCapacityFull(ctx, account, tt.ramMB); err != nil || full != tt.full {
			t.Fatalf("full for %d MB: %v %v", tt.ramMB, full, err)
		}
	}
	// A pausing session still holds its VM's memory; a paused one does not.
	exec(`UPDATE sandbox_sessions SET state='pausing', kind='persistent' WHERE id=$1`, first.ID)
	if id, found := claim(); found {
		t.Fatalf("claimed %s while the first session pauses", id)
	}
	exec(`UPDATE sandbox_sessions SET state='paused', paused_at=now() WHERE id=$1`, first.ID)
	for _, want := range []string{large.ID, small.ID} {
		if id, found := claim(); !found || id != want {
			t.Fatalf("claimed %s %v, want %s", id, found, want)
		}
	}
	exec(`UPDATE sandbox_sessions SET ram_mb=$2 WHERE id=$1`, large.ID, limit)
	if c, err = s.SandboxPipelineCapacity(ctx, account); err != nil || c.Pressure != "memory_limit" {
		t.Fatalf("over the memory limit %+v %v", c, err)
	}
	// With nothing live, one item larger than the whole limit starts.
	exec(`UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE account_id=$1`, account)
	exec(`UPDATE agent_runs SET state='cancelled', finished_at=now(), lease_token=NULL, lease_owner=NULL, lease_expires_at=NULL WHERE id=$1`, run.ID)
	huge := admitSandbox(t, s, agents.SandboxAdmission{RAMMB: limit + 512})
	if id, found := claim(); !found || id != huge.ID {
		t.Fatalf("an idle account's large session: %s %v", id, found)
	}
}
