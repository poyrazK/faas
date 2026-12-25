// adr: 20261224162000
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// fanoutRig drives the members of a fan-out as agentd would.
type fanoutRig struct {
	t    *testing.T
	pool *pgxpool.Pool
	s    *agents.Store
}

func newFanoutRig(t *testing.T) fanoutRig {
	pool, s := deliveryFixture(t)
	return fanoutRig{t, pool, s}
}

func (r fanoutRig) exec(sql string, args ...any) {
	r.t.Helper()
	if _, err := r.pool.Exec(context.Background(), sql, args...); err != nil {
		r.t.Fatal(err)
	}
}

// claim takes the oldest queued run and marks it running.
func (r fanoutRig) claim() agents.Claim {
	r.t.Helper()
	ctx, lease := context.Background(), uuid.NewString()
	claim, found, err := r.s.ClaimRun(ctx, "agentd-1", lease, ttl, maxLive(20))
	if err != nil || !found {
		r.t.Fatalf("claim %v %v", found, err)
	}
	if err := r.s.MarkRunning(ctx, claim.RunID, lease, "agents-1", "agent-"+claim.RunID, 1000); err != nil {
		r.t.Fatal(err)
	}
	return claim
}

// finish ends a claimed run; result empty means the harness exited with 1.
func (r fanoutRig) finish(c agents.Claim, spent int64, result string) {
	r.t.Helper()
	ctx, exit := context.Background(), 0
	f := agents.Finish{State: agents.StateSucceeded, ExitCode: &exit, Result: json.RawMessage(result), LogTail: "log of " + c.RunID}
	if result == "" {
		exit = 1
		f.State, f.Result = agents.StateFailed, nil
	}
	if c.KeepWorkspace {
		if err := r.s.ReserveWorkspace(ctx, account, c.RunID, c.LeaseToken, "k/"+c.RunID); err != nil {
			r.t.Fatal(err)
		}
		f.Workspace = &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 1}
	}
	if spent > 0 {
		r.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, $3, 1)`, c.RunID, account, spent)
	}
	if err := r.s.FinishRun(ctx, account, c.RunID, c.LeaseToken, f); err != nil {
		r.t.Fatal(err)
	}
}

func (r fanoutRig) advance() []agents.FanoutEnd {
	r.t.Helper()
	ends, _, err := r.s.AdvanceFanouts(context.Background(), 0, 10, true)
	if err != nil {
		r.t.Fatal(err)
	}
	return ends
}

func (r fanoutRig) idle() {
	r.t.Helper()
	if c, found, err := r.s.ClaimRun(context.Background(), "agentd-1", uuid.NewString(), ttl, maxLive(20)); err != nil || found {
		r.t.Fatalf("something was queued: %+v %v", c, err)
	}
}

// The candidates run, the cheapest that succeeded wins, and only the run the
// caller started delivers and is announced.
func TestFanoutDeliversTheCheapest(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	in := agents.Admission{Agent: "reviewer", GitHub: pr7, DedupeKey: "pr-7", Fanout: &api.AgentFanout{Count: 3, Variants: []string{"codex", "claude-code"}, Pick: "cheapest"}}
	run := admit(t, r.s, in)
	if run.State != agents.StateRunning || run.Fanout == nil || len(run.Fanout.Members) != 3 {
		t.Fatalf("admitted %+v %+v", run, run.Fanout)
	}
	if again := admit(t, r.s, in); again.ID != run.ID {
		t.Fatalf("the same dedupe key fanned out twice: %s", again.ID)
	}
	var claims []agents.Claim
	presets := map[string]int{} // candidates queue together, so in any order
	for range 3 {
		c := r.claim()
		if c.RunID == run.ID {
			t.Fatal("the run that fans out was claimed")
		}
		presets[c.Override.Preset]++
		claims = append(claims, c)
	}
	if presets["codex"] != 2 || presets["claude-code"] != 1 {
		t.Fatalf("candidates ran %v", presets)
	}
	r.idle()
	r.finish(claims[0], 500, `{"comment":"dear"}`)
	r.finish(claims[1], 0, "")
	if ends := r.advance(); len(ends) != 0 {
		t.Fatalf("decided with one still running: %+v", ends)
	}
	r.finish(claims[2], 200, `{"comment":"cheap"}`)
	if ends := r.advance(); len(ends) != 1 || ends[0].PickedBy != api.AgentFanoutPickCheapest {
		t.Fatalf("ends %+v", ends)
	}
	c := claimOne(t, r.s)
	if c.RunID != run.ID || c.Body != "cheap" {
		t.Fatalf("delivery %+v", c)
	}
	if _, err := r.s.EndDeliveryAttempt(ctx, c, agents.DeliveryResult{Outcome: agents.DeliveryDelivered, ExternalID: "1"}); err != nil {
		t.Fatal(err)
	}
	got := runState(t, r.s, run.ID)
	if got.State != agents.StateSucceeded || got.FinishedAt == nil || got.Fanout.WinnerRunID != claims[2].RunID {
		t.Fatalf("ended %+v %+v", got, got.Fanout)
	}
	if out, err := r.s.RunOutputs(ctx, account, run.ID); err != nil || string(out.Result) != `{"comment": "cheap"}` && string(out.Result) != `{"comment":"cheap"}` || !strings.Contains(out.LogTail, claims[2].RunID) {
		t.Errorf("outputs %+v %v", out, err)
	}
	if len(announced(t, r.pool, run.ID)) != 1 {
		t.Error("the run was not announced once")
	}
	for _, c := range claims {
		if n := len(announced(t, r.pool, c.RunID)); n != 0 {
			t.Errorf("candidate %s was announced", c.RunID)
		}
		if m := runState(t, r.s, c.RunID).Member; m == nil || m.RunID != run.ID || m.Role != api.AgentFanoutCandidate {
			t.Errorf("member %+v", m)
		}
	}
	list, err := r.s.Runs(ctx, account, agents.RunFilter{Limit: 50})
	if err != nil || len(list) != 1 || list[0].ID != run.ID {
		t.Errorf("listed %d runs %v", len(list), err)
	}
	if totals, err := r.s.RunTotals(ctx, account, run.ID); err != nil || totals.ModelSpendMillicents != 700 {
		t.Errorf("totals %+v %v", totals, err)
	}
	if ends := r.advance(); len(ends) != 0 {
		t.Errorf("ended again: %+v", ends)
	}
}

// Every candidate counts toward the daily runs, the run that fans out does not.
func TestFanoutCountsItsCandidates(t *testing.T) {
	r := newFanoutRig(t)
	in := agents.Admission{Limits: roomy, Fanout: &api.AgentFanout{Count: 3, Pick: "first"}}
	in.Limits.RunsPerDay = 2
	in.AccountID, in.Agent, in.Trigger = account, "triage", "api"
	var limit *agents.LimitError
	if _, _, err := r.s.AdmitRun(context.Background(), in); !errors.As(err, &limit) || limit.Limit != "AgentRunsPerDay" {
		t.Fatal("three candidates were admitted under a limit of two")
	}
	var rows int
	if err := r.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_runs`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a refused fan-out left %d runs %v", rows, err)
	}
	in.Limits.RunsPerDay = 3
	admit(t, r.s, in)
}

func TestFanoutFirstCancelsTheRest(t *testing.T) {
	r := newFanoutRig(t)
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 3, Pick: "first"}})
	a, b := r.claim(), r.claim()
	r.finish(b, 0, `{"n":2}`)
	if ends := r.advance(); len(ends) != 1 || ends[0].State != agents.StateSucceeded {
		t.Fatalf("ends %+v", ends)
	}
	if got := runState(t, r.s, run.ID); got.Fanout.WinnerRunID != b.RunID || got.State != agents.StateSucceeded {
		t.Fatalf("ended %+v", got.Fanout)
	}
	if got := runState(t, r.s, a.RunID); got.CancelRequestedAt == nil {
		t.Error("the running candidate goes on")
	}
	r.idle()
}

func TestFanoutWithoutAWinner(t *testing.T) {
	r := newFanoutRig(t)
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest",
		Checks: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}}}})
	r.finish(r.claim(), 0, `{"ok":false}`)
	r.finish(r.claim(), 0, "")
	r.advance()
	got := runState(t, r.s, run.ID)
	if got.State != agents.StateFailed || got.OutcomeCode != "no_candidate_passed" || got.Fanout.Members[0].Verdict != "failed" || got.Fanout.Members[0].Reason == "" {
		t.Fatalf("ended %+v %+v", got, got.Fanout)
	}
}

// The test command runs on the candidate's files, without tools or models,
// and its exit code decides.
func TestFanoutTestCommand(t *testing.T) {
	r := newFanoutRig(t)
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest", Test: "npm test"}})
	for range 2 {
		c := r.claim()
		if !c.KeepWorkspace {
			t.Fatal("a candidate to test keeps no files")
		}
		r.finish(c, 0, `{}`)
	}
	r.advance()
	r.advance() // a second look starts no second test
	first, second := r.claim(), r.claim()
	r.idle()
	for _, c := range []agents.Claim{first, second} {
		if c.Override.TestCommand != "npm test" || c.Continue == nil || c.KeepWorkspace {
			t.Fatalf("test %+v continues %+v", c.Override, c.Continue)
		}
		if tainted, err := r.s.RunTainted(context.Background(), account, c.RunID); err != nil || !tainted {
			t.Errorf("the test of an agent's files is trusted: %v", err)
		}
	}
	r.finish(first, 0, "")
	r.finish(second, 0, `{}`)
	r.advance()
	got := runState(t, r.s, run.ID)
	if got.State != agents.StateSucceeded || got.Fanout.PickedBy != api.AgentFanoutPickedOnly || got.Fanout.WinnerRunID != second.Continue.FromRunID {
		t.Fatalf("ended %+v", got.Fanout)
	}
	// A follow-up goes on from the winner's files.
	prompt := "now the docs"
	next := admit(t, r.s, agents.Admission{Prompt: &prompt, ContinueFrom: run.ID})
	if c := r.claim(); c.RunID != next.ID || c.Continue == nil || c.Continue.FromRunID != second.Continue.FromRunID || c.Override.TestCommand != "" {
		t.Errorf("follow-up %+v from %+v", c.Override, c.Continue)
	}
}

func TestFanoutJudge(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	prompt := "fix it"
	run := admit(t, r.s, agents.Admission{Prompt: &prompt, Fanout: &api.AgentFanout{Count: 3, Pick: "judge", Judge: &api.AgentFanoutJudge{Preset: "claude-code", Instructions: "be strict"}}})
	r.finish(r.claim(), 100, `{"n":1}`)
	dear := r.claim()
	r.finish(dear, 900, `{"n":2}`)
	r.finish(r.claim(), 0, "")
	r.advance()
	r.advance()
	judge := r.claim()
	r.idle()
	if judge.Override.Preset != "claude-code" || !judge.Override.ModelsOnly || judge.Prompt == nil || !strings.Contains(*judge.Prompt, "be strict") {
		t.Fatalf("judge %+v", judge)
	}
	best := 0
	for _, m := range runState(t, r.s, run.ID).Fanout.Members {
		if m.RunID == dear.RunID {
			best = m.Ordinal
		}
	}
	in, err := r.s.JudgeInputs(ctx, account, judge.RunID)
	if err != nil || len(in.Candidates) != 2 || !strings.Contains(in.Task, prompt) || !strings.Contains(string(in.Candidates[best].Result), "2") {
		t.Fatalf("judge inputs %+v %v", in, err)
	}
	if _, err := r.s.JudgeInputs(ctx, account, run.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("a run that is no judge got inputs: %v", err)
	}
	r.finish(judge, 0, fmt.Sprintf(`{"winner":%d,"reason":"handles the edge case"}`, best))
	r.advance()
	got := runState(t, r.s, run.ID)
	if got.State != agents.StateSucceeded || got.Fanout.PickedBy != "judge" || got.Fanout.WinnerRunID != dear.RunID || got.Fanout.Reason != "handles the edge case" {
		t.Fatalf("ended %+v", got.Fanout)
	}
}

func TestCancelFanout(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest"}})
	c := r.claim()
	if _, err := r.s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	r.advance()
	r.idle() // the queued candidate is cancelled
	if got := runState(t, r.s, run.ID); got.State != agents.StateRunning {
		t.Fatalf("ended before its candidate: %s", got.State)
	}
	if err := r.s.FinishRun(ctx, account, c.RunID, c.LeaseToken, agents.Finish{State: agents.StateCancelled, OutcomeCode: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	r.advance()
	if got := runState(t, r.s, run.ID); got.State != agents.StateCancelled || len(announced(t, r.pool, run.ID)) != 1 {
		t.Fatalf("after the cancel: %+v", got)
	}
}

// A version's fan-out applies to its runs, except where one run is asked for.
func TestVersionFanoutAppliesToItsRuns(t *testing.T) {
	r := newFanoutRig(t)
	version := spec()
	version.Fanout = &api.AgentFanout{Count: 2, Pick: "cheapest"}
	if _, v, err := r.s.AddVersion(context.Background(), account, "triage", version, 10); err != nil || v.Fanout == nil || v.Fanout.Count != 2 {
		t.Fatalf("version %+v %v", v.Fanout, err)
	}
	if run := admit(t, r.s, agents.Admission{}); run.Fanout == nil || len(run.Fanout.Members) != 2 {
		t.Errorf("run %+v", run.Fanout)
	}
	if run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 1}}); run.Fanout != nil || run.State != agents.StateQueued {
		t.Errorf("count 1 fanned out: %+v", run)
	}
}

// adr: 20261224162000 — an offer promises the price and the most of one run,
// so a run charged under one does not fan out; the same agent's own runs do.
func TestSoldRunsDoNotFanOut(t *testing.T) {
	s, pool := offered(t)
	ctx := context.Background()
	fanned := spec()
	fanned.Fanout = &api.AgentFanout{Count: 2, Pick: api.AgentFanoutPickCheapest}
	if _, _, err := s.AddVersion(ctx, account, "triage", fanned, 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PutOffer(ctx, account, "triage", offer(500), 5); err != nil {
		t.Fatal(err)
	}
	sold, err := admitErr(s, agents.Admission{TenantID: tenant})
	if err != nil || sold.Fanout != nil || sold.State != agents.StateQueued {
		t.Fatalf("sold run %+v %v", sold, err)
	}
	if _, err := admitErr(s, agents.Admission{TenantID: tenant, Fanout: fanned.Fanout}); !errors.Is(err, agents.ErrFanoutSold) {
		t.Fatalf("explicit fan-out of a sold run: %v", err)
	}
	own, err := admitErr(s, agents.Admission{})
	if err != nil || own.Fanout == nil || len(own.Fanout.Members) != 2 {
		t.Fatalf("own run %+v %v", own, err)
	}
	var charges int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_charge_queue`).Scan(&charges); err != nil || charges != 1 {
		t.Fatalf("queued charges %d %v", charges, err)
	}
}

// A run with a context keeps no files, so its version's test could never
// pass: it runs once. A fan-out without a test still applies.
func TestVersionFanoutWithAContext(t *testing.T) {
	r := newFanoutRig(t)
	r.exec(`INSERT INTO agent_contexts (account_id, name) VALUES ($1, 'shop')`, account)
	for test, members := range map[string]int{"npm test": 0, "": 2} {
		version := spec()
		version.Fanout = &api.AgentFanout{Count: 2, Pick: "cheapest", Test: test}
		if _, _, err := r.s.AddVersion(context.Background(), account, "triage", version, 10); err != nil {
			t.Fatal(err)
		}
		run := admit(t, r.s, agents.Admission{Context: &agents.RunContext{Name: "shop"}})
		if got := run.Fanout; members == 0 && got != nil || members > 0 && (got == nil || len(got.Members) != members) {
			t.Errorf("test %q: %+v", test, got)
		}
	}
}
