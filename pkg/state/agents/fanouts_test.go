// adr: 20261224162000
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// fanoutRig drives the members of a fan-out as agentd would.
type fanoutRig struct {
	t    *testing.T
	pool *pgxpool.Pool
	s    *agents.Store
}

func newFanoutRig(t *testing.T) fanoutRig {
	pool, s := deliveryFixture(t)
	r := fanoutRig{t, pool, s.WithRunFanout(anyRunFanout)}
	// Variants and a judge need a model of their own.
	models := map[string]string{"openai": uuid.NewString(), "anthropic": uuid.NewString()}
	for provider, id := range models {
		r.exec(`INSERT INTO outbound_integrations (id, account_id, enabled, owner_kind, ai_provider) VALUES ($1, $2, true, 'customer', $3)`, id, account, provider)
	}
	for _, name := range []string{"triage", "reviewer"} {
		_, latest, err := s.Agent(context.Background(), account, name)
		if err != nil {
			t.Fatal(err)
		}
		latest.Integrations = models
		r.addVersion(name, latest.VersionSpec)
	}
	return r
}

func anyRunFanout(string, api.Plan) bool { return true }

func (r fanoutRig) addVersion(agent string, v agents.VersionSpec) agents.Version {
	r.t.Helper()
	_, added, err := r.s.AddVersion(context.Background(), account, agent, v, 20)
	if err != nil {
		r.t.Fatal(err)
	}
	return added
}

// kept lists the members whose workspace has not expired.
func (r fanoutRig) kept() map[string]bool {
	r.t.Helper()
	rows, err := r.pool.Query(context.Background(), `SELECT run_id::text FROM agent_run_workspaces WHERE status = 'kept' AND expires_at > now()`)
	if err != nil {
		r.t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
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
	ends, _, err := r.s.AdvanceFanouts(context.Background(), 0, 10, true, true)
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
	// The version's own preset is no override: it may have its own command.
	if presets[""] != 2 || presets["claude-code"] != 1 {
		t.Fatalf("candidates ran %v", presets)
	}
	for i, m := range run.Fanout.Members {
		if want := in.Fanout.Variants[i%2]; m.Preset != want {
			t.Errorf("candidate %d is shown as %q, want %s", m.Ordinal, m.Preset, want)
		}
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

// Under escalate one candidate runs at a time, on the next preset and with
// all the first one was given, until one passes.
func TestFanoutEscalates(t *testing.T) {
	r := newFanoutRig(t)
	prompt := "fix it"
	run := admit(t, r.s, agents.Admission{Prompt: &prompt, Inputs: json.RawMessage(`{"n": 7}`), InputUntrusted: true, AIBudgetMillicents: 4000,
		Fanout: &api.AgentFanout{Count: 3, Pick: "escalate", Variants: []string{"codex", "claude-code"}, AIBudgetMillicents: 9000,
			Checks: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}}}})
	first := r.claim()
	r.idle()
	if ends := r.advance(); len(ends) != 0 {
		t.Fatalf("ended while the first one runs: %+v", ends)
	}
	r.finish(first, 100, `{"ok":false}`)
	r.advance()
	second := r.claim()
	r.idle()
	if second.Override.Preset == first.Override.Preset || second.Prompt == nil || *second.Prompt != prompt || string(second.Inputs) != string(first.Inputs) ||
		second.AIBudgetMillicents != first.AIBudgetMillicents || second.TenantID != first.TenantID || second.AgentVersion != first.AgentVersion {
		t.Fatalf("the second candidate %+v does not match the first %+v", second, first)
	}
	var same bool
	if err := r.pool.QueryRow(context.Background(), `SELECT a.input_untrusted AND b.input_untrusted AND a.trigger=b.trigger AND a.version_fixed=b.version_fixed
		AND a.requested_ai_budget_millicents=b.requested_ai_budget_millicents AND b.dedupe_key IS NULL FROM agent_runs a, agent_runs b WHERE a.id=$1 AND b.id=$2`,
		first.RunID, second.RunID).Scan(&same); err != nil || !same {
		t.Fatalf("the second candidate's row differs from the first's: %v %v", same, err)
	}
	r.finish(second, 200, `{"ok":true}`)
	if ends := r.advance(); len(ends) != 1 || ends[0].State != agents.StateSucceeded {
		t.Fatalf("ends %+v", ends)
	}
	got := runState(t, r.s, run.ID)
	if got.Fanout.WinnerRunID != second.RunID || got.Fanout.PickedBy != api.AgentFanoutPickedOnly || len(got.Fanout.Members) != 2 {
		t.Fatalf("ended %+v", got.Fanout)
	}
	r.idle()
}

// A later candidate hears why each one before it did not pass, unless the
// fan-out keeps that from it, and starts tainted when one of them was.
func TestEscalationPassesOnWhatFailed(t *testing.T) {
	r := newFanoutRig(t)
	startsTainted := func(runID string) (tainted bool) {
		t.Helper()
		if err := r.pool.QueryRow(context.Background(), `SELECT input_untrusted FROM agent_runs WHERE id=$1`, runID).Scan(&tainted); err != nil {
			t.Fatal(err)
		}
		return tainted
	}
	fanout := api.AgentFanout{Count: 3, Pick: "escalate", Test: "npm test"}
	admit(t, r.s, agents.Admission{Fanout: &fanout})
	first := r.claim()
	if first.EarlierTries != nil {
		t.Fatalf("the first candidate hears of %+v", first.EarlierTries)
	}
	r.finish(first, 0, `{"n":1}`)
	r.advance()
	test := r.claim()
	if test.Override.TestCommand == "" || test.EarlierTries != nil {
		t.Fatalf("claimed %+v, want the test, which hears of none", test)
	}
	r.finish(test, 0, "")
	r.advance()
	second := r.claim()
	want := agentfanout.EarlierTry{Ordinal: 1, Reason: "the test command exited with code 1", Result: json.RawMessage(`{"n": 1}`),
		TestCommand: "npm test", TestOutput: "log of " + test.RunID}
	if len(second.EarlierTries) != 1 || !reflect.DeepEqual(second.EarlierTries[0], want) {
		t.Fatalf("the second candidate hears of %+v, want %+v", second.EarlierTries, want)
	}
	if startsTainted(second.RunID) {
		t.Error("the second candidate starts tainted after a clean one")
	}
	r.exec(`INSERT INTO agent_run_capability_summaries (run_id, account_id, tainted_at, taint_source) VALUES ($1, $2, now(), 'web')`, second.RunID, account)
	r.finish(second, 0, "")
	r.exec(`UPDATE agent_runs SET outcome_message='result.json lacks "summary"' WHERE id=$1`, second.RunID)
	r.advance()
	third := r.claim()
	if len(third.EarlierTries) != 2 || third.EarlierTries[1].Detail != `result.json lacks "summary"` || third.EarlierTries[1].RunOutput != "log of "+second.RunID || third.EarlierTries[1].TestCommand != "" {
		t.Fatalf("the third candidate hears of %+v", third.EarlierTries)
	}
	if !startsTainted(third.RunID) {
		t.Error("the third candidate reads what a tainted one wrote, and does not start tainted")
	}
	r.finish(third, 0, "")
	r.advance()

	fanout.Retry, fanout.Test = api.AgentFanoutRetryFresh, ""
	admit(t, r.s, agents.Admission{Fanout: &fanout})
	r.finish(r.claim(), 0, "")
	r.advance()
	if fresh := r.claim(); fresh.EarlierTries != nil {
		t.Fatalf("a fresh candidate hears of %+v", fresh.EarlierTries)
	}
}

// An agentd without feedback queues the next candidate untainted after a
// tainted one. Claimed by one that has it, it must not read what that one left.
func TestUntaintedCandidateDoesNotHearOfATaintedOne(t *testing.T) {
	r := newFanoutRig(t)
	admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Pick: "escalate"}})
	first := r.claim()
	r.exec(`INSERT INTO agent_run_capability_summaries (run_id, account_id, tainted_at, taint_source) VALUES ($1, $2, now(), 'web')`, first.RunID, account)
	r.finish(first, 0, "")
	r.advance()
	r.exec(`UPDATE agent_runs SET input_untrusted=false WHERE state='queued'`)
	if second := r.claim(); second.RunID == first.RunID || second.EarlierTries != nil {
		t.Fatalf("an untainted candidate hears of %+v", second.EarlierTries)
	}
}

// A checkout, its installation and the GitHub target reach the later
// candidate too.
func TestEscalationKeepsTheCheckout(t *testing.T) {
	r := newFanoutRig(t)
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Pick: "escalate"}})
	r.exec(`UPDATE agent_runs SET checkout_repository='acme/web', checkout_commit=repeat('a', 40), checkout_installation_id=42,
		github_repository='acme/web', github_number=12, github_installation_id=42 WHERE id=$1`, run.ID)
	r.finish(r.claim(), 0, "")
	r.advance()
	got := runState(t, r.s, r.claim().RunID)
	if got.Checkout == nil || got.Checkout.Repository != "acme/web" || got.Checkout.InstallationID != 42 || got.GitHub == nil || got.GitHub.Number != 12 {
		t.Fatalf("checkout %+v target %+v", got.Checkout, got.GitHub)
	}
}

func TestEscalationEndsAtTheSpendCap(t *testing.T) {
	r := newFanoutRig(t)
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 3, Pick: "escalate"}})
	r.finish(r.claim(), 0, "")
	r.exec(`UPDATE accounts SET overage_cap_cents=500 WHERE id=$1`, account)
	r.exec(`INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents)
		VALUES ($1, date_trunc('month', timezone('UTC', now()))::date, 500, 512)`, account)
	r.advance()
	r.idle()
	got := runState(t, r.s, run.ID)
	if got.State != agents.StateFailed || got.OutcomeCode != "no_candidate_passed" || !strings.Contains(got.OutcomeMessage, "1 of 3 were started") || !strings.Contains(got.OutcomeMessage, "spend cap") {
		t.Fatalf("ended %s %s %q", got.State, got.OutcomeCode, got.OutcomeMessage)
	}
}

// An escalation ends, and does not start a try that cannot help. claim gives
// each run a cap of 1000, which is more than the 800 they share.
func TestEscalationEndsWithoutAnotherTry(t *testing.T) {
	for name, tc := range map[string]struct {
		before func(r fanoutRig, runID string, first agents.Claim)
		reason string
	}{
		"cancelled": {func(r fanoutRig, _ string, first agents.Claim) {
			r.exec(`UPDATE agent_runs SET state='cancelled', outcome_code='cancelled', finished_at=now(), lease_token=NULL, lease_expires_at=NULL WHERE id=$1`, first.RunID)
		}, "ended with cancelled"},
		"the step stops waiting": {func(r fanoutRig, runID string, first agents.Claim) {
			r.finish(first, 0, "")
			r.exec(`UPDATE agent_runs SET workflow_wait_until=now()+make_interval(secs=>timeout_sec-1) WHERE id=$1`, runID)
		}, "stops waiting"},
		"the shared budget refused it": {func(r fanoutRig, _ string, first agents.Claim) {
			r.finish(first, 0, "")
			r.exec(`UPDATE agent_runs SET outcome_code='budget_exhausted' WHERE id=$1`, first.RunID)
		}, "shared budget"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFanoutRig(t)
			run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 3, Pick: "escalate", AIBudgetMillicents: 800}})
			tc.before(r, run.ID, r.claim())
			r.advance()
			r.idle()
			got := runState(t, r.s, run.ID)
			if got.State != agents.StateFailed || got.OutcomeCode != "no_candidate_passed" || !strings.Contains(got.OutcomeMessage, tc.reason) {
				t.Fatalf("ended %s %s %q", got.State, got.OutcomeCode, got.OutcomeMessage)
			}
		})
	}
}

// Under cheapest, a try that already cost more than one that passed is
// cancelled while the others go on.
func TestCheapestStopsDearerTries(t *testing.T) {
	r := newFanoutRig(t)
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 3, Pick: "cheapest"}})
	cheap, dear, open := r.claim(), r.claim(), r.claim()
	r.finish(cheap, 100, `{"n":1}`)
	r.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, 101, 1)`, dear.RunID, account)
	if ends := r.advance(); len(ends) != 0 {
		t.Fatalf("ended while a try can still win: %+v", ends)
	}
	if got := runState(t, r.s, dear.RunID); got.CancelRequestedAt == nil {
		t.Error("the dearer try goes on")
	}
	if got := runState(t, r.s, open.RunID); got.CancelRequestedAt != nil {
		t.Error("the try that can still win was cancelled")
	}
	r.finish(open, 0, "")
	r.advance()
	got := runState(t, r.s, run.ID)
	if got.State != agents.StateSucceeded || got.Fanout.WinnerRunID != cheap.RunID || got.Fanout.PickedBy != "cheapest" {
		t.Fatalf("ended %s %+v", got.State, got.Fanout)
	}
	for _, m := range got.Fanout.Members {
		if m.RunID == dear.RunID && (m.Verdict != "stopped" || !strings.Contains(m.Reason, "already cost more")) {
			t.Errorf("the dearer try %+v", m)
		}
	}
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
	// Of the files kept for the test only the winner's stay longer than a day.
	if kept := r.kept(); len(kept) != 2 {
		t.Errorf("kept %v after the decision", kept)
	}
	r.exec(`UPDATE agent_run_workspaces SET expires_at = expires_at - interval '25 hours'`)
	if kept := r.kept(); len(kept) != 1 || !kept[got.Fanout.WinnerRunID] {
		t.Errorf("kept %v, winner %s", kept, got.Fanout.WinnerRunID)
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
	run := admit(t, r.s, agents.Admission{Prompt: &prompt, AIBudgetMillicents: 4321, Fanout: &api.AgentFanout{Count: 3, Pick: "judge", Judge: &api.AgentFanoutJudge{Preset: "claude-code", Instructions: "be strict"}}})
	r.finish(r.claim(), 100, `{"n":1}`)
	dear := r.claim()
	r.finish(dear, 900, `{"n":2}`)
	r.finish(r.claim(), 0, "")
	r.advance()
	r.advance()
	judge := r.claim()
	r.idle()
	if judge.AIBudgetMillicents != 4321 {
		t.Errorf("the judge may spend %d, not what the request allows", judge.AIBudgetMillicents)
	}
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
	s.WithRunFanout(anyRunFanout)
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

// A later try gets the context version the first one ran with. Once the
// context is deleted no other try starts, and the run ends.
func TestEscalationKeepsTheContextVersion(t *testing.T) {
	r := newFanoutRig(t)
	r.exec(`INSERT INTO agent_contexts (account_id, name) VALUES ($1, 'shop')`, account)
	run := admit(t, r.s, agents.Admission{Context: &agents.RunContext{Name: "shop"}, Fanout: &api.AgentFanout{Count: 3, Pick: "escalate"}})
	first, pinned := r.claim(), uuid.NewString()
	r.exec(`UPDATE agent_run_contexts SET version_id=$2, pinned_at=now() WHERE run_id=$1`, first.RunID, pinned)
	r.finish(first, 0, "")
	r.advance()
	second := r.claim()
	var got string
	if err := r.pool.QueryRow(context.Background(), `SELECT coalesce(version_id::text, '') FROM agent_run_contexts WHERE run_id=$1`, second.RunID).Scan(&got); err != nil || got != pinned {
		t.Fatalf("the second try is pinned to %q %v, want %s", got, err, pinned)
	}
	r.exec(`UPDATE agent_contexts SET deleted_at=now()`)
	r.finish(second, 0, "")
	r.advance()
	r.idle()
	if ended := runState(t, r.s, run.ID); ended.State != agents.StateFailed || !strings.Contains(ended.OutcomeMessage, "2 of 3 were started: the run's context was deleted") {
		t.Fatalf("ended %s %q", ended.State, ended.OutcomeMessage)
	}
}

// adr: 20261224162000 §6 — a request is checked against the version it runs.
func TestRequestedFanoutFitsItsVersion(t *testing.T) {
	r := newFanoutRig(t)
	models := r.addVersion("triage", func() agents.VersionSpec {
		v := spec()
		_, latest, err := r.s.Agent(context.Background(), account, "triage")
		if err != nil {
			t.Fatal(err)
		}
		v.Integrations = latest.Integrations
		v.Fanout = &api.AgentFanout{Count: 2, Pick: "cheapest", Checks: []api.AgentTestExpect{{Pointer: "/ok", Exists: new(bool)}}}
		return v
	}())
	plain := r.addVersion("triage", spec()) // the latest: no models, no fan-out
	ask := func(version int, f api.AgentFanout) (agents.Run, error) {
		return admitErr(r.s, agents.Admission{Version: version, Fanout: &f})
	}
	both := api.AgentFanout{Variants: []string{"codex", "claude-code"}}
	if run, err := ask(models.Version, both); err != nil || run.Fanout == nil {
		t.Errorf("fits its version, not the latest: %v", err)
	}
	run, err := ask(models.Version, api.AgentFanout{Extend: true, Count: 3})
	if err != nil || run.Fanout == nil || len(run.Fanout.Spec.Checks) != 1 || run.Fanout.Spec.Count != 3 || run.Fanout.Spec.Extend {
		t.Errorf("extended %+v %v", run.Fanout, err)
	}
	for want, f := range map[string]api.AgentFanout{
		"needs a model integration": both,
		"not a fan-out":             {Count: 1, Test: "npm test"},
		"set count":                 {Extend: true},
		"limit of 8":                {Count: 9},
	} {
		var refused *agents.FanoutError
		if _, err := ask(plain.Version, f); !errors.As(err, &refused) || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", f, err, want)
		}
	}
	r.exec(`INSERT INTO agent_contexts (account_id, name) VALUES ($1, 'shop')`, account)
	if _, err := admitErr(r.s, agents.Admission{Context: &agents.RunContext{Name: "shop"}, Fanout: &api.AgentFanout{Count: 2, Test: "true"}}); err == nil {
		t.Error("a test was accepted for a run that keeps no files")
	}
}

// Turning the platform flag off stops the fan-outs versions declare.
func TestVersionFanoutNeedsTheFlag(t *testing.T) {
	r := newFanoutRig(t)
	version := spec()
	version.Fanout = &api.AgentFanout{Count: 2, Pick: "cheapest"}
	r.addVersion("triage", version)
	for name, enabled := range map[string]func(string, api.Plan) bool{
		"off": func(id string, plan api.Plan) bool { return id != account || plan != api.PlanPro }, "unset": nil,
	} {
		r.s.WithRunFanout(enabled)
		if run := admit(t, r.s, agents.Admission{Trigger: "trigger"}); run.Fanout != nil || run.State != agents.StateQueued {
			t.Errorf("%s: %+v", name, run.Fanout)
		}
	}
}

// A follow-up keeps the harness of the try it continues, so it cannot sell a
// preset that must not be sold.
func TestSoldFollowUpKeepsToOfferablePresets(t *testing.T) {
	s, pool := offered(t)
	keeper := spec()
	keeper.KeepWorkspace = true
	ctx := context.Background()
	if _, _, err := s.AddVersion(ctx, account, "triage", keeper, 10); err != nil {
		t.Fatal(err)
	}
	first := admit(t, s, agents.Admission{TenantID: tenant})
	r := fanoutRig{t, pool, s}
	r.finish(r.claim(), 0, `{}`)
	if _, _, err := s.PutOffer(ctx, account, "triage", offer(500), 5); err != nil {
		t.Fatal(err)
	}
	prompt := "go on"
	next := agents.Admission{Prompt: &prompt, ContinueFrom: first.ID}
	if _, err := admitErr(s, next); err != nil {
		t.Fatalf("a codex follow-up: %v", err)
	}
	r.exec(`INSERT INTO agent_run_overrides (run_id, account_id, harness_preset) VALUES ($1, $2, 'claude-code')`, first.ID, account)
	if _, err := admitErr(s, next); !errors.Is(err, agents.ErrPresetNotOfferable) {
		t.Fatalf("a claude-code follow-up: %v", err)
	}
}

// Files kept only for a test leave the account's own kept workspaces alone,
// whether the candidate ends before the decision or after it.
func TestFanoutTestFilesDoNotCount(t *testing.T) {
	r := newFanoutRig(t)
	keeper := spec()
	keeper.KeepWorkspace = true
	if _, _, err := r.s.CreateAgent(context.Background(), account, "keeper", "", keeper, 10); err != nil {
		t.Fatal(err)
	}
	limit := api.AgentRunWorkspacesKept[api.PlanPro.PlanIndex()]
	own := map[string]bool{}
	for range limit {
		run := admit(t, r.s, agents.Admission{Agent: "keeper"})
		r.finish(r.claim(), 0, `{}`)
		own[run.ID] = true
	}
	mine := func(when string, want int) {
		t.Helper()
		n := 0
		for id := range r.kept() {
			if own[id] {
				n++
			}
		}
		if n != want {
			t.Errorf("%s: %d of the account's own workspaces are left, want %d", when, n, want)
		}
	}
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 3, Pick: "first", Test: "npm test"}})
	tested, late := r.claim(), r.claim()
	r.finish(tested, 0, `{}`)
	mine("before the test", limit)
	r.advance()
	check := r.claim()
	for check.Override.TestCommand == "" { // the third candidate was queued first
		check = r.claim()
	}
	r.finish(check, 0, `{}`)
	r.advance()
	if got := runState(t, r.s, run.ID); got.Fanout.WinnerRunID != tested.RunID {
		t.Fatalf("ended %+v", got.Fanout)
	}
	r.finish(late, 0, `{}`)
	if d := r.workspaceLasts(late.RunID); d > 24*time.Hour || !r.kept()[tested.RunID] {
		t.Errorf("the late candidate's files last %v, want at most a day, and the winner's %v", d, r.kept()[tested.RunID])
	}
	mine("after the decision", limit-1) // the winner's takes one place, the losers' none
}

// An agent that keeps workspaces keeps the winner's: its losers do not push
// out the account's own, and its test and judge keep nothing.
func TestKeepingAgentKeepsOnlyTheWinner(t *testing.T) {
	r := newFanoutRig(t)
	_, latest, err := r.s.Agent(context.Background(), account, "triage")
	if err != nil {
		t.Fatal(err)
	}
	latest.KeepWorkspace = true
	version := r.addVersion("triage", latest.VersionSpec)
	limit := api.AgentRunWorkspacesKept[api.PlanPro.PlanIndex()]
	for range limit {
		admit(t, r.s, agents.Admission{Version: version.Version})
		r.finish(r.claim(), 0, `{}`)
	}
	run := admit(t, r.s, agents.Admission{Version: version.Version, Fanout: &api.AgentFanout{Count: 2, Pick: "judge", Test: "true"}})
	for range 2 {
		r.finish(r.claim(), 0, `{}`)
	}
	if n := len(r.kept()); n != limit+2 {
		t.Errorf("%d workspaces kept before the decision, want %d", n, limit+2)
	}
	r.advance()
	for range 2 {
		c := r.claim()
		if c.KeepWorkspace || c.Override.TestCommand == "" {
			t.Errorf("a test keeps its files: %+v", c.Override)
		}
		r.finish(c, 0, `{}`)
	}
	r.advance()
	judge := r.claim()
	if judge.KeepWorkspace || !judge.Override.ModelsOnly {
		t.Errorf("the judge keeps its files: %+v", judge.Override)
	}
	r.finish(judge, 0, `{"winner":1,"reason":"better"}`)
	r.advance()
	got := runState(t, r.s, run.ID)
	// The loser's stay for a day, so that a person may choose it.
	if kept := r.kept(); len(kept) != limit+2 || !kept[got.Fanout.WinnerRunID] {
		t.Errorf("%d kept after the decision, the winner's %v", len(kept), kept[got.Fanout.WinnerRunID])
	}
	r.exec(`UPDATE agent_run_workspaces SET expires_at = expires_at - interval '25 hours'`)
	if kept := r.kept(); len(kept) != limit+1 || !kept[got.Fanout.WinnerRunID] {
		t.Errorf("%d kept a day later, the winner's %v", len(kept), kept[got.Fanout.WinnerRunID])
	}
}

// adr: 20261214155209 — at the account's spend cap no test and no judge
// starts, and the fan-out still ends.
func TestFanoutEndsAtTheSpendCap(t *testing.T) {
	for name, tc := range map[string]struct {
		fanout api.AgentFanout
		state  string
	}{
		"test":  {api.AgentFanout{Count: 2, Pick: "cheapest", Test: "true"}, agents.StateFailed},
		"judge": {api.AgentFanout{Count: 2, Pick: "judge"}, agents.StateSucceeded},
	} {
		t.Run(name, func(t *testing.T) {
			r := newFanoutRig(t)
			run := admit(t, r.s, agents.Admission{Fanout: &tc.fanout})
			r.finish(r.claim(), 900, `{"n":1}`)
			cheap := r.claim()
			r.finish(cheap, 100, `{"n":2}`)
			r.exec(`UPDATE accounts SET overage_cap_cents=500 WHERE id=$1`, account)
			r.exec(`INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents)
				VALUES ($1, date_trunc('month', timezone('UTC', now()))::date, 500, 512)`, account)
			if ends := r.advance(); len(ends) != 1 {
				t.Fatalf("ends %+v", ends)
			}
			r.idle()
			got := runState(t, r.s, run.ID)
			if got.State != tc.state || tc.state == agents.StateSucceeded && (got.Fanout.WinnerRunID != cheap.RunID || !strings.Contains(got.Fanout.Reason, "spend cap")) {
				t.Errorf("ended %s %+v", got.State, got.Fanout)
			}
			if tc.state == agents.StateFailed && !strings.Contains(got.Fanout.Members[0].Reason, "spend cap") {
				t.Errorf("reason %q", got.Fanout.Members[0].Reason)
			}
		})
	}
}

// A fan-out is one run to what compares, groups and learns from an agent's
// runs: its tries are not runs of their own there.
func TestFanoutIsOneRunToTheRest(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	_, latest, err := r.s.Agent(ctx, account, "triage")
	if err != nil {
		t.Fatal(err)
	}
	latest.RecordContent, latest.KeepWorkspace, latest.Checkpoints = true, true, true
	latest.Memory = &api.AgentMemory{Provider: "openai", Model: "gpt-5-mini"}
	version := r.addVersion("triage", latest.VersionSpec)
	start := func(f api.AgentFanout) agents.Run {
		return admit(t, r.s, agents.Admission{Version: version.Version, Fanout: &f})
	}
	won := start(api.AgentFanout{Count: 3, Pick: "judge"})
	loser := r.claim()
	if !loser.Memory || !loser.Checkpoints {
		t.Fatalf("a candidate without its version's memory or checkpoints: %+v", loser)
	}
	r.exec(`INSERT INTO agent_run_checkpoints (run_id, attempt, step, account_id, status, storage_key, sha256, size_bytes, has_session, expires_at)
		VALUES ($1, 1, 0, $2, 'kept', 'k', repeat('a', 64), 1, false, now() + interval '7 days')`, loser.RunID, account)
	live, err := sqlc.New().AccountAgentMemory(ctx, r.pool, account)
	if err != nil || len(live) != 1 || live[0].Vms != 1 {
		t.Errorf("live memory %+v %v, want the one candidate", live, err)
	}
	r.finish(loser, 100, "")
	r.finish(r.claim(), 200, `{"n":1}`)
	r.finish(r.claim(), 300, `{"n":2}`)
	r.advance()
	judge := r.claim()
	if judge.Memory || judge.Checkpoints || judge.KeepWorkspace {
		t.Errorf("the judge remembers or keeps something: %+v", judge)
	}
	r.finish(judge, 50, `{"winner":0}`)
	r.advance()
	var jobs, checkpoints int
	if err := r.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_run_memory_jobs), (SELECT count(*) FROM agent_run_checkpoints WHERE expires_at > now())`).Scan(&jobs, &checkpoints); err != nil || jobs != 1 || checkpoints != 0 {
		t.Errorf("%d runs to remember, want the winner; %d checkpoints of losers; %v", jobs, checkpoints, err)
	}
	winner := runState(t, r.s, won.ID).Fanout.WinnerRunID
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_memory_jobs WHERE run_id = $1`, winner).Scan(&jobs); err != nil || jobs != 1 {
		t.Errorf("the winner %s is not remembered: %v", winner, err)
	}

	start(api.AgentFanout{Count: 2})
	r.finish(r.claim(), 1000, "")
	r.finish(r.claim(), 1000, "")
	r.advance()
	failures, err := r.s.RunFailures(ctx, account, "triage", 7)
	if err != nil || failures.Finished != 2 || failures.Failed != 1 || len(failures.Groups) != 1 || failures.Groups[0].Runs != 1 {
		t.Errorf("failures %+v %v", failures, err)
	}
	r.exec(`UPDATE agent_runs SET version_fixed = false`)
	stats, err := sqlc.New().AgentVersionRunStats(ctx, r.pool, sqlc.AgentVersionRunStatsParams{AgentID: won.AgentID, Version: int32(version.Version), MaxRows: 100,
		JudgingOutcomes: api.AgentRunJudgingOutcomes()})
	if err != nil || stats.Finished != 2 || stats.Failed != 1 || stats.SpentMillicents != 2650 {
		t.Errorf("a rollout sees %+v %v", stats, err)
	}
	r.exec(`SELECT append_agent_run_event($1::uuid, $2::uuid, 'tool_finished', '{"tool":"web_fetch","status":"ok"}', 1000)`, winner, account)
	compared, err := r.s.Stats(ctx, account, "triage", time.Now().Add(-time.Hour))
	if err != nil || compared.Runs != 2 || len(compared.Versions) != 1 || compared.Versions[0].Succeeded != 1 || compared.Versions[0].Failed != 1 ||
		compared.Versions[0].ModelSpendMillicents != 2650 || len(compared.Tools) != 1 {
		t.Errorf("the stats see %+v %v", compared, err)
	}
}

// A follow-up about the same pull request goes on from the winner, never
// from a try that lost.
func TestFollowUpSkipsTheLosers(t *testing.T) {
	r := newFanoutRig(t)
	keeper := spec()
	keeper.KeepWorkspace = true
	version := r.addVersion("triage", keeper)
	r.exec(`UPDATE github_installations SET installation_id = $1`, installation)
	checkout := &agents.Checkout{Repository: pr7.Repository, Commit: strings.Repeat("a", 40), InstallationID: installation}
	run := admit(t, r.s, agents.Admission{Version: version.Version, GitHub: pr7, Checkout: checkout, Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest"}})
	cheap, dear := r.claim(), r.claim()
	r.finish(cheap, 100, `{}`)
	prompt := "and the docs"
	follow := agents.Admission{Version: version.Version, GitHub: pr7, Checkout: checkout, Prompt: &prompt, FollowUp: true, Trigger: "workflow"}
	if next := admit(t, r.s, follow); next.ContinuedFrom != "" {
		t.Errorf("continued %s of an open fan-out", next.ContinuedFrom)
	}
	r.finish(dear, 900, `{}`)
	r.advance()
	if got := runState(t, r.s, run.ID); got.Fanout.WinnerRunID != cheap.RunID {
		t.Fatalf("ended %+v", got.Fanout)
	}
	if next := admit(t, r.s, follow); next.ContinuedFrom != cheap.RunID {
		t.Errorf("continued %q, not the winner %s", next.ContinuedFrom, cheap.RunID)
	}
}

// adr: 20261231160000 §1 — every try of a fan-out works on one commit, also
// when the branch moves between them.
func TestFanoutSharesTheBranchHead(t *testing.T) {
	for _, f := range []api.AgentFanout{{Count: 2, Pick: "cheapest"}, {Count: 2, Pick: api.AgentFanoutPickEscalate}} {
		r := newFanoutRig(t)
		r.exec(`UPDATE github_installations SET installation_id = $1`, installation)
		run := admit(t, r.s, agents.Admission{Checkout: &agents.Checkout{Repository: "acme/app", Branch: "main"}, Fanout: &f})
		head := strings.Repeat("a", 40)
		starting := func() agents.Claim { // agentd pins before the VM boots
			c, found, err := r.s.ClaimRun(t.Context(), "agentd-1", uuid.NewString(), ttl, maxLive(20))
			if err != nil || !found {
				t.Fatalf("claim %v %v", found, err)
			}
			return c
		}
		first := starting()
		if got, err := r.s.PinCheckout(t.Context(), first.RunID, first.LeaseToken, head); err != nil || got != head {
			t.Fatalf("first %q %v", got, err)
		}
		if f.Pick == api.AgentFanoutPickEscalate {
			if err := r.s.MarkRunning(t.Context(), first.RunID, first.LeaseToken, "agents-1", "agent-1", 1000); err != nil {
				t.Fatal(err)
			}
			r.finish(first, 0, "")
			r.advance()
		}
		second := starting()
		if f.Pick == api.AgentFanoutPickEscalate {
			if second.Checkout.Commit != head { // it started from the pinned task
				t.Fatalf("second try %+v", second.Checkout)
			}
		} else if got, err := r.s.PinCheckout(t.Context(), second.RunID, second.LeaseToken, strings.Repeat("b", 40)); err != nil || got != head {
			t.Fatalf("second %q %v", got, err)
		}
		if got := runState(t, r.s, run.ID); got.Checkout.Commit != head {
			t.Fatalf("fan-out %+v", got.Checkout)
		}
	}
}

// adr: 20261224190100 — a member stopped by the budget its fan-out shares is
// told so, not that its own cap was too small.
func TestSharedBudgetStopIsNamed(t *testing.T) {
	r := newFanoutRig(t)
	admit(t, r.s, agents.Admission{AIBudgetMillicents: 500_000, Fanout: &api.AgentFanout{Count: 2, AIBudgetMillicents: 300_000}})
	a, b := r.claim(), r.claim()
	spend(t, r.pool, a.RunID, false)
	r.exec(`INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls, refused_at) VALUES ($1, $2, 100000, 1, now())`, b.RunID, account)
	r.exec(`UPDATE agent_run_ai_spend SET spent_millicents = 199000 WHERE run_id = $1`, a.RunID)
	r.exec(`UPDATE agent_runs SET ai_budget_millicents = 500000 WHERE id = $1`, b.RunID)
	r.finish(b, 0, "")
	got := runState(t, r.s, b.RunID)
	if got.OutcomeCode != api.AgentOutcomeBudgetExhausted || !strings.Contains(got.OutcomeMessage, "$3.00 that the fan-out's runs share") {
		t.Errorf("outcome %s %q", got.OutcomeCode, got.OutcomeMessage)
	}
}

// schedd asks by its event whether a workflow step's run fans out.
func TestWorkflowRunFansOut(t *testing.T) {
	r := newFanoutRig(t)
	link := func(step string) *agents.WorkflowLink {
		id := uuid.NewString()
		return &agents.WorkflowLink{RunID: id, Step: step, Event: api.WorkflowAgentEventName(id, step, 1), Wait: time.Minute, FanoutWait: time.Hour}
	}
	many, one := link("many"), link("one")
	admit(t, r.s, agents.Admission{Trigger: "workflow", Workflow: many, Fanout: &api.AgentFanout{Count: 2}})
	admit(t, r.s, agents.Admission{Trigger: "workflow", Workflow: one})
	for event, want := range map[string]bool{many.Event: true, one.Event: false} {
		if got, err := r.s.WorkflowRunFansOut(context.Background(), event); err != nil || got != want {
			t.Errorf("%s: %v %v", event, got, err)
		}
		var long bool
		if err := r.pool.QueryRow(context.Background(), `SELECT workflow_wait_until > now() + interval '30 minutes' FROM agent_runs WHERE workflow_event = $1`, event).Scan(&long); err != nil || long != want {
			t.Errorf("%s waits long: %v %v", event, long, err)
		}
	}
}

// adr: 20261224162000 amendment 2 — presets are compared by the tries that say
// something about them.
func TestPresetStats(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	stats := func() map[string]api.AgentPresetStats {
		t.Helper()
		got, err := r.s.Stats(ctx, account, "triage", time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]api.AgentPresetStats{}
		for _, p := range got.Presets {
			p.P50MS = 0
			out[p.Preset] = p
		}
		return out
	}
	own := agentVersionPreset(t, r)
	other := map[string]string{"codex": "claude-code", "claude-code": "codex"}[own]
	both := api.AgentFanout{Count: 2, Pick: "cheapest", Variants: []string{own, other}}
	pair := func(f api.AgentFanout) (mine, others agents.Claim) {
		admit(t, r.s, agents.Admission{Fanout: &f})
		mine, others = r.claim(), r.claim()
		if mine.Override.Preset != "" {
			mine, others = others, mine
		}
		return mine, others
	}

	// The cheaper one wins; both passed.
	mine, others := pair(both)
	r.finish(mine, 100, `{}`)
	r.finish(others, 300, `{}`)
	r.advance()
	// The other one fails; what it spent counts.
	mine, others = pair(both)
	r.finish(mine, 200, `{}`)
	r.finish(others, 50, "")
	r.advance()
	// Gregale ended one: it is a try and nothing more, and neither is its spend counted.
	mine, others = pair(both)
	r.finish(mine, 0, `{}`)
	r.finish(others, 9000, "")
	r.exec(`UPDATE agent_runs SET outcome_code='transport_failed' WHERE id=$1`, others.RunID)
	r.advance()
	want := map[string]api.AgentPresetStats{
		own:   {Preset: own, Runs: 3, Tries: 3, Passed: 3, Won: 3, ModelSpendMillicents: 300},
		other: {Preset: other, Runs: 3, Tries: 3, Passed: 1, Failed: 1, ModelSpendMillicents: 350},
	}
	if got := stats(); !reflect.DeepEqual(got, want) {
		t.Fatalf("stats %+v, want %+v", got, want)
	}

	// A test that failed counts, one that Gregale ended does not.
	tested := both
	tested.Test = "npm test"
	mine, others = pair(tested)
	r.finish(mine, 0, `{}`)
	r.finish(others, 0, `{}`)
	r.advance()
	for range 2 {
		test := r.claim()
		r.finish(test, 0, "")
		if test.Continue.FromRunID == mine.RunID {
			r.exec(`UPDATE agent_runs SET outcome_code='transport_failed', exit_code=NULL WHERE id=$1`, test.RunID)
		}
	}
	r.advance()
	got := stats()
	if m, o := got[own], got[other]; m.Tries != 4 || m.Failed != 0 || o.Tries != 4 || o.Failed != 2 {
		t.Errorf("after the tests %+v", got)
	}

	// Runs without a fan-out compare no presets.
	if plain, err := r.s.Stats(ctx, account, "reviewer", time.Now().Add(-time.Hour)); err != nil || plain.Presets != nil {
		t.Errorf("presets %+v %v", plain.Presets, err)
	}
}

func agentVersionPreset(t *testing.T, r fanoutRig) string {
	t.Helper()
	_, latest, err := r.s.Agent(context.Background(), account, "triage")
	if err != nil {
		t.Fatal(err)
	}
	return latest.Harness.Preset
}
