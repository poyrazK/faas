package agents_test

// adr: 20261227160000 §3 — a fix picks runs that can be replayed, tests one
// after another as hidden runs that act on nothing, and is applied once.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPromptFixes(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	id := uuid.NewString()
	exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, id)
	first := spec()
	first.KeepWorkspace = true
	first.CapabilityPolicy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{
		{Name: api.AgentCapabilityWebFetch, Mode: api.AgentCapabilityAllow}, {Name: api.AgentCapabilitySandbox, Mode: api.AgentCapabilityAllow}}}
	agent, _, err := s.CreateAgent(ctx, id, "triage", "", first, 10)
	if err != nil {
		t.Fatal(err)
	}
	add := func(state, trigger string, age int) string {
		run := uuid.NewString()
		exec(`INSERT INTO agent_runs (id, account_id, agent_id, agent_version, trigger, state, outcome_code, timeout_sec, queued_at, finished_at)
			VALUES ($1, $2, $3, 1, $4, $5, NULL, 60, now()-make_interval(mins=>$6::int), now())`, run, id, agent.ID, trigger, state, age)
		if state == "failed" {
			exec(`UPDATE agent_runs SET exit_code=1 WHERE id=$1`, run)
		}
		return run
	}
	failed, dev := add("failed", "api", 1), add("failed", "dev", 2)
	add("failed", "api", 3) // not one of the group's
	add("cancelled", "api", 4)
	var good []string
	for i := range api.AgentPromptFixReplaysPerKind + 1 {
		good = append(good, add("succeeded", "api", 10+i))
	}

	in := agents.NewPromptFix{AccountID: id, AgentID: agent.ID, ExplanationRunID: uuid.NewString(), GroupID: "g1", BaseVersion: 1, Prompt: "Better {{x}}",
		Untrusted: true, BudgetMillicents: 1000, FailedRuns: []string{dev}, PerDay: 2}
	if _, _, err := s.CreatePromptFix(ctx, in); !errors.Is(err, agents.ErrNoReplayableRuns) {
		t.Fatalf("a dev run was picked: %v", err)
	}
	// No prompt changes these, and a replay would seem to: it delivers
	// nothing, and Gregale rarely loses a run twice.
	undelivered, lost := add("failed", "api", 3), add("failed", "api", 3)
	exec(`UPDATE agent_runs SET outcome_code='delivery_failed' WHERE id=$1`, undelivered)
	exec(`UPDATE agent_runs SET outcome_code='lease_lost', exit_code=NULL WHERE id=$1`, lost)
	in.FailedRuns = []string{undelivered, lost}
	if _, _, err := s.CreatePromptFix(ctx, in); !errors.Is(err, agents.ErrNoReplayableRuns) {
		t.Fatalf("a run that says nothing about the prompt was picked: %v", err)
	}
	// The members of a fan-out all repeat their parent's input.
	parent := add("succeeded", "api", 30)
	exec(`INSERT INTO agent_run_fanouts (run_id, account_id, spec) VALUES ($1, $2, '{}')`, parent, id)
	member := add("succeeded", "api", 0)
	exec(`INSERT INTO agent_run_fanout_members (run_id, fanout_run_id, account_id, role, ordinal) VALUES ($1, $2, $3, 'candidate', 0)`, member, parent, id)
	in.FailedRuns = []string{dev, failed}
	fix, existing, err := s.CreatePromptFix(ctx, in)
	if err != nil || existing || fix.State != api.AgentPromptFixTesting || fix.AppID != "" || fix.Agent != "triage" || len(fix.Replays) != 1+api.AgentPromptFixReplaysPerKind {
		t.Fatalf("%+v %v %v", fix, existing, err)
	}
	if fix.Replays[0].PastRunID != failed || fix.Replays[1].PastRunID != good[0] || fix.Replays[0].PastState != "failed" {
		t.Fatalf("replays %+v", fix.Replays)
	}
	if again, existing, err := s.CreatePromptFix(ctx, in); err != nil || !existing || again.ID != fix.ID {
		t.Fatalf("a second fix started: %v %v", existing, err)
	}
	if _, err := s.AgentPromptFix(ctx, uuid.NewString(), "triage", fix.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account read it: %v", err)
	}

	due, err := s.ClaimPromptFixes(ctx, time.Minute, 10)
	if err != nil || len(due) != 1 {
		t.Fatalf("%+v %v", due, err)
	}
	if more, err := s.ClaimPromptFixes(ctx, time.Minute, 10); err != nil || len(more) != 0 {
		t.Fatalf("claimed twice: %+v %v", more, err)
	}
	admission := agents.Admission{AccountID: id, Agent: "triage", Trigger: api.AgentRunTriggerTest, Inputs: json.RawMessage(`{}`), Limits: roomy, AIBudgetMillicents: 700}
	for range 2 { // the second finds the replay started
		if err := s.StartPromptFixReplay(ctx, due[0], 1, admission, true); err != nil {
			t.Fatal(err)
		}
	}
	fix, err = s.PromptFix(ctx, id, agent.ID, fix.ID)
	if err != nil || fix.Replays[0].ReplayRunID == "" || !fix.Replays[0].Capped {
		t.Fatalf("%+v %v", fix.Replays, err)
	}
	var prompt, policy string
	var runs int
	var keep, hidden bool
	if err := pool.QueryRow(ctx, `SELECT v.prompt_template, v.capability_policy::text, v.keep_workspace, r.agent_id<>$2::uuid,
		(SELECT count(*) FROM agent_runs WHERE trigger='test') FROM agent_runs r JOIN agent_versions v ON v.agent_id=r.agent_id AND v.version=r.agent_version WHERE r.id=$1::uuid`,
		fix.Replays[0].ReplayRunID, agent.ID).Scan(&prompt, &policy, &keep, &hidden, &runs); err != nil {
		t.Fatal(err)
	}
	var got api.AgentCapabilityPolicy
	if err := json.Unmarshal([]byte(policy), &got); err != nil {
		t.Fatal(err)
	}
	if prompt != "Better {{x}}" || keep || !hidden || runs != 1 || got.Mode(api.AgentCapabilitySandbox) != api.AgentCapabilityDeny || got.Mode(api.AgentCapabilityWebFetch) != api.AgentCapabilityAllow {
		t.Fatalf("replay %q keep=%v hidden=%v runs=%d %s", prompt, keep, hidden, runs, policy)
	}
	exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents) VALUES ($1, $2, 250)`, fix.Replays[0].ReplayRunID, id)
	if err := s.JudgePromptFixReplay(ctx, fix.ID, 1, api.AgentPromptFixFixed, 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.JudgePromptFixReplay(ctx, fix.ID, 1, api.AgentPromptFixWorse, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyPromptFix(ctx, id, "triage", fix.ID, 10); !errors.Is(err, agents.ErrFixNotReady) {
		t.Fatalf("applied while testing: %v", err)
	}
	if err := s.FinishPromptFix(ctx, fix.ID, api.AgentPromptFixReady, "", 0, ""); err != nil {
		t.Fatal(err)
	}
	fix, err = s.ApplyPromptFix(ctx, id, "triage", fix.ID, 10)
	if err != nil || fix.State != api.AgentPromptFixApplied || fix.AppliedVersion != 2 || fix.Count(api.AgentPromptFixFixed) != 1 || fix.SpendMillicents() != 250 {
		t.Fatalf("%+v %v", fix, err)
	}
	if _, v, err := s.Agent(ctx, id, "triage"); err != nil || v.Version != 2 || v.PromptTemplate != "Better {{x}}" || !v.KeepWorkspace {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := s.ApplyPromptFix(ctx, id, "triage", fix.ID, 10); !errors.Is(err, agents.ErrFixNotReady) {
		t.Fatalf("applied twice: %v", err)
	}

	// One that failed before any replay started does not use up the day's limit.
	unused, _, err := s.CreatePromptFix(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.OpenPromptFix(ctx, unused.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.PromptFix(ctx, id, agent.ID, unused.ID); err != nil || got.State != api.AgentPromptFixOpening || got.OpeningAt == nil {
		t.Fatalf("%+v %v", got, err)
	}
	if err := s.FinishPromptFix(ctx, unused.ID, api.AgentPromptFixFailed, "", 0, ""); err != nil {
		t.Fatal(err)
	}

	// The agent moved on, and the day's limit holds.
	second, _, err := s.CreatePromptFix(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishPromptFix(ctx, second.ID, api.AgentPromptFixReady, "", 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyPromptFix(ctx, id, "triage", second.ID, 10); !errors.Is(err, agents.ErrFixOutdated) {
		t.Fatalf("applied over a newer version: %v", err)
	}
	var limit *agents.LimitError
	if _, _, err := s.CreatePromptFix(ctx, in); !errors.As(err, &limit) || limit.Limit != "AgentPromptFixesPerDay" {
		t.Fatalf("over the day's limit: %v", err)
	}
	if list, err := s.PromptFixes(ctx, id, "triage"); err != nil || len(list) != 3 || list[0].ID != second.ID {
		t.Fatalf("%+v %v", list, err)
	}
}

// adr: 20261227160000 amendment 1 — the second try is linked with its run, is
// tested on the same runs, and happens once.
func TestPromptFixSecondTry(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	id := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, id); err != nil {
		t.Fatal(err)
	}
	agent, _, err := s.CreateAgent(ctx, id, "triage", "", spec(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAgent(ctx, id, "explainer", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	var past []string
	for _, state := range []string{"failed", "succeeded"} {
		run := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO agent_runs (id, account_id, agent_id, agent_version, trigger, state, exit_code, timeout_sec, queued_at, finished_at)
			VALUES ($1, $2, $3, 1, 'api', $4, CASE WHEN $4='failed' THEN 1 ELSE 0 END, 60, now(), now())`, run, id, agent.ID, state); err != nil {
			t.Fatal(err)
		}
		past = append(past, run)
	}
	fix, _, err := s.CreatePromptFix(ctx, agents.NewPromptFix{AccountID: id, AgentID: agent.ID, ExplanationRunID: uuid.NewString(), GroupID: "g1", BaseVersion: 1,
		Prompt: "First {{x}}", BudgetMillicents: 1000, FailedRuns: past[:1], PerDay: 2})
	if err != nil || fix.Attempt() != 1 || len(fix.Current()) != 2 {
		t.Fatalf("%+v %v", fix, err)
	}
	if err := s.JudgePromptFixReplay(ctx, fix.ID, 1, api.AgentPromptFixStillFails, 0, ""); err != nil {
		t.Fatal(err)
	}
	link := agents.FailureLink{AgentID: agent.ID, GroupID: "g1", Version: 1, PerDay: 5, PromptFixID: fix.ID}
	a := agents.Admission{AccountID: id, Agent: "explainer", Trigger: "api", Inputs: json.RawMessage(`{}`), Limits: roomy, Failure: &link}
	run, existing, err := s.AdmitRun(ctx, a)
	if err != nil || existing {
		t.Fatalf("%v %v", existing, err)
	}
	if again, existing, err := s.AdmitRun(ctx, a); err != nil || !existing || again.ID != run.ID {
		t.Fatalf("a second explanation started: %v %v", existing, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='succeeded', finished_at=now() WHERE id=$1`, run.ID); err != nil {
		t.Fatal(err)
	}
	// The fix has its second try, so another one is refused with its run.
	if _, _, err := s.AdmitRun(ctx, a); !errors.Is(err, agents.ErrFixNotReady) {
		t.Fatalf("a third try was admitted: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents) VALUES ($1, $2, 40)`, run.ID, id); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"Second {{x}}", "Third {{x}}"} {
		if err := s.RetryPromptFix(ctx, fix.ID, prompt, true); err != nil {
			t.Fatal(err)
		}
	}
	fix, err = s.PromptFix(ctx, id, agent.ID, fix.ID)
	if err != nil || fix.Prompt != "Second {{x}}" || fix.FirstPrompt != "First {{x}}" || fix.RetryRunID != run.ID || !fix.Untrusted || fix.SpendMillicents() != 40 {
		t.Fatalf("%+v %v", fix, err)
	}
	now := fix.Current()
	if len(fix.Replays) != 4 || len(now) != 2 || now[0].Position != 3 || now[0].PastRunID != past[0] || now[0].Verdict != "" || now[1].PastRunID != past[1] || fix.Count(api.AgentPromptFixStillFails) != 0 {
		t.Fatalf("replays %+v", fix.Replays)
	}
	if samples, err := s.FailureSamples(ctx, id, past); err != nil || len(samples) != 2 {
		t.Fatalf("%+v %v", samples, err)
	}
	if samples, err := s.FailureSamples(ctx, uuid.NewString(), past); err != nil || len(samples) != 0 {
		t.Fatalf("another account read them: %+v %v", samples, err)
	}
}
