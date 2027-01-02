// adr: 20261218233807
package agentcontexts_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func testsAllowed(context.Context, string) (bool, error) { return true, nil }

// testedPackage is shop with a live version 1 and saved tests.
func testedPackage(t *testing.T, req api.PutAgentContextTestsRequest) (*agentcontexts.Store, *pgxpool.Pool) {
	t.Helper()
	s, pool := open(t)
	s.WithSuiteAgents(func(_ context.Context, _, agent string) (agentcontexts.SuiteAgent, error) {
		if agent != "triage" {
			return agentcontexts.SuiteAgent{}, agentcontexts.ErrSuiteAgent
		}
		return agentcontexts.SuiteAgent{Version: 4, Cases: []api.AgentTest{{Name: "hint", Advisory: true},
			{Name: "main", Expect: []api.AgentTestExpect{{Pointer: "/ok", Equals: json.RawMessage(`true`)}}}}}, nil
	})
	if _, err := s.Push(context.Background(), acct, api.PlanPro, bundle(t, "shop", map[string]string{"instructions/ui.md": "Use Dialog.\n"}), "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutTests(context.Background(), acct, "shop", req); err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func propose(t *testing.T, s *agentcontexts.Store, correction string) api.AgentContextProposal {
	t.Helper()
	p, err := s.Propose(context.Background(), acct, api.PlanPro, "shop", api.AgentContextProposalRequest{Correction: correction})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func proposal(t *testing.T, s *agentcontexts.Store, id string) api.AgentContextProposal {
	t.Helper()
	p, err := s.Proposal(context.Background(), acct, "shop", id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Amendment 18 — automatic tests run the agent's required cases on a new
// proposal once, and the proposal shows the result.
func TestAutomaticTestsOfAgentCases(t *testing.T) {
	ctx := context.Background()
	suite := api.AgentContextSuiteRequest{Agent: "triage"}
	s, pool := testedPackage(t, api.PutAgentContextTestsRequest{Suite: suite})
	early := propose(t, s, "Before the tests were automatic.")
	if got := proposal(t, s, early.ID); got.TestsPending || got.Tests != nil {
		t.Fatalf("tests that are not automatic wait: %+v", got)
	}
	if _, err := s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: suite, Automatic: true, MaxCostMillicents: 5000}); err != nil {
		t.Fatal(err)
	}
	p := propose(t, s, "Never use alert().")
	if got := proposal(t, s, p.ID); !got.TestsPending {
		t.Fatalf("a new proposal does not wait for its tests: %+v", got)
	}
	for range 2 { // another replica starts nothing more
		if err := s.AdvanceTests(ctx, testsAllowed, 10); err != nil {
			t.Fatal(err)
		}
	}
	got := proposal(t, s, p.ID)
	if got.Tests == nil || !got.TestsPending || !got.Tests.Automatic || got.Tests.MaxCostMillicents != 5000 || got.Tests.AgentVersion != 4 ||
		len(got.Tests.Tasks) != 1 || got.Tests.Tasks[0].Name != "main" || got.Tests.TrialList != nil {
		t.Fatalf("tests = %+v", got.Tests)
	}
	if list, err := s.ListSuites(ctx, acct, "shop"); err != nil || len(list) != 1 {
		t.Fatalf("suites = %+v, %v", list, err)
	}
	w, err := s.ClaimSuiteTrial(ctx, "w", true, true)
	if err != nil || w.Agent != "triage" || w.AgentVersion != 4 || w.Case == nil || w.Case.Name != "main" || len(w.Case.Expect) != 1 {
		t.Fatalf("trial = %+v, %v", w, err)
	}

	// The cost of a hosted trial is its run's, whose key has the run's ID.
	const run = "aaaaaaaa-0000-4000-8000-000000000001"
	w.Phase, w.Handle = agentcontexts.SuitePhaseRun, run
	if err := s.SaveSuiteTrial(ctx, w, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_runs (account_id, run_key, source, input_tokens, cost_millicents) VALUES ($1, $2, 'agent_run', 700, 5000)`,
		acct, "agent-run:"+run); err != nil {
		t.Fatal(err)
	}
	if err := s.AdvanceTests(ctx, testsAllowed, 10); err != nil {
		t.Fatal(err)
	}
	w.Outcome = api.AgentContextSuiteTrialCancelled
	if err := s.FinishSuiteTrial(ctx, w); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishSuites(ctx, 10); err != nil {
		t.Fatal(err)
	}
	suiteNow, err := s.Suite(ctx, acct, "shop", got.Tests.ID)
	if err != nil || suiteNow.State != api.AgentContextSuiteCancelled || suiteNow.ErrorCode != "agent_context_suite_spending_limit" ||
		suiteNow.TrialList[0].CostMillicents != 5000 || suiteNow.TrialList[0].InputTokens != 700 || suiteNow.TrialList[0].AgentRunID != run {
		t.Fatalf("suite over its limit = %+v, %v", suiteNow, err)
	}
	if got := proposal(t, s, p.ID); got.TestsPending {
		t.Fatal("tests that were stopped are still pending")
	}
}

func TestAutomaticTestsSkipAndStop(t *testing.T) {
	ctx := context.Background()
	s, _ := testedPackage(t, api.PutAgentContextTestsRequest{Suite: api.AgentContextSuiteRequest{Agent: "triage"}, Automatic: true})
	denied := propose(t, s, "One.")
	if err := s.AdvanceTests(ctx, func(context.Context, string) (bool, error) { return false, nil }, 10); err != nil {
		t.Fatal(err)
	}
	if got := proposal(t, s, denied.ID); got.TestsPending || got.TestsError != "agent_contexts_unavailable" {
		t.Fatalf("without the capability = %+v", got)
	}
	gone := propose(t, s, "Two.")
	s.WithSuiteAgents(func(context.Context, string, string) (agentcontexts.SuiteAgent, error) {
		return agentcontexts.SuiteAgent{Version: 5}, nil
	})
	if err := s.AdvanceTests(ctx, testsAllowed, 10); err != nil {
		t.Fatal(err)
	}
	if got := proposal(t, s, gone.ID); got.TestsError != "agent_context_suite_no_cases" {
		t.Fatalf("without a test case = %+v", got)
	}
	if _, err := s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: api.AgentContextSuiteRequest{Agent: "triage"}}); !errors.Is(err, agentcontexts.ErrNoCases) {
		t.Fatalf("saving tests without a case = %v", err)
	}
	if _, err := s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: suiteRequest(0), Automatic: true}); err != nil {
		t.Fatal(err)
	}
	p := propose(t, s, "Three.")
	if err := s.AdvanceTests(ctx, testsAllowed, 10); err != nil {
		t.Fatal(err)
	}
	// Turning them off stops what started by itself.
	if _, err := s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: suiteRequest(0)}); err != nil {
		t.Fatal(err)
	}
	if got := proposal(t, s, p.ID); got.Tests == nil || got.Tests.State != api.AgentContextSuiteCancelled || got.TestsPending {
		t.Fatalf("after turning off = %+v", got.Tests)
	}
}

// Amendment 18 — a failed run of the customer's own agent becomes a task.
func TestSavedTasksFromFailedRuns(t *testing.T) {
	ctx := context.Background()
	s, pool := testedPackage(t, api.PutAgentContextTestsRequest{Suite: suiteRequest(0)})
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.Resolve(ctx, acct, "shop", 1)
	if err != nil {
		t.Fatal(err)
	}
	const agentRun, agent = "bbbbbbbb-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002"
	exec(`INSERT INTO agents (id, account_id, name) VALUES ($1, $2, 'triage')`, agent, acct)
	exec(`INSERT INTO agent_runs (id, account_id, agent_id, state, outcome_message) VALUES ($1, $2, $3, 'failed', 'no result')`, agentRun, acct, agent)
	for key, note := range map[string]string{"task-42": "It used alert().", "agent-run:" + agentRun: "agent run failed", "suite-1-1": "a trial"} {
		exec(`WITH r AS (INSERT INTO agent_context_runs (account_id, run_key, source, resolution_id) VALUES ($1, $2, 'header', $3) RETURNING id)
			INSERT INTO agent_context_run_outcomes (run_id, result, note) SELECT id, 'failure', $4 FROM r`, acct, key, res.ID, note)
	}
	task := api.AgentContextSuiteTask{Name: "no-alert", Prompt: "Add a delete button.", Check: []string{"sh", "-c", "npm test"}, FromRun: "task-42"}
	out, err := s.AddTestTask(ctx, acct, "shop", task)
	if err != nil || len(out.Suite.Tasks) != 3 || out.Suite.Tasks[2].FromRun != "task-42" {
		t.Fatalf("added = %+v, %v", out.Suite, err)
	}
	failures, err := s.FailedRuns(ctx, acct, "shop")
	if err != nil || len(failures) != 2 {
		t.Fatalf("failures = %+v, %v", failures, err)
	}
	for _, f := range failures {
		if f.Run == "task-42" && (f.Reason != "It used alert()." || f.TestedBy != "no-alert" || f.Agent != "") ||
			f.Run != "task-42" && (f.Reason != "no result" || f.Agent != "triage" || f.TestedBy != "") {
			t.Fatalf("failure = %+v", f)
		}
	}
	if _, err := s.AddTestTask(ctx, acct, "shop", task); !errors.Is(err, agentcontexts.ErrTestTask) {
		t.Fatalf("the same name again = %v", err)
	}
	if _, err := s.AddTestTask(ctx, acct, "shop", api.AgentContextSuiteTask{Name: "Bad name", Prompt: "x"}); err == nil {
		t.Fatal("a bad name was saved")
	}
	if _, err := s.RemoveTestTask(ctx, acct, "shop", "gone"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("removing an unknown task = %v", err)
	}
	for _, name := range []string{"dialog", "toast"} {
		if _, err := s.RemoveTestTask(ctx, acct, "shop", name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.RemoveTestTask(ctx, acct, "shop", "no-alert"); !errors.Is(err, agentcontexts.ErrTestTask) {
		t.Fatalf("removing the last task = %v", err)
	}
	if err := s.DeleteTests(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTestTask(ctx, acct, "shop", task); !errors.Is(err, agentcontexts.ErrNoSavedTests) {
		t.Fatalf("adding to no tests = %v", err)
	}
}

// Amendment 18 — pull requests run automatic tests when the package has no
// check settings of its own, and say so when the tests cannot run.
func TestPullRequestsRunSavedTests(t *testing.T) {
	r := newCheckRig(t)
	ctx := context.Background()
	if err := r.s.DeleteChecks(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Push(ctx, acct, api.PlanPro, *r.pkg("Use Dialog.\n"), "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: suiteRequest(0), Automatic: true, MaxCostMillicents: 7000}); err != nil {
		t.Fatal(err)
	}
	change := agentcontexts.PullRequestPackage{Before: r.pkg("Use Dialog.\n"), After: r.pkg("Use alert().\n")}
	if c := r.push(c1, change); c.State != api.AgentContextCheckRunning {
		t.Fatalf("check = %+v", c)
	}
	if out, err := r.s.Checks(ctx, acct, "shop"); err != nil || !out.Enabled || !out.FromTests || out.MaxCostMillicents != 7000 {
		t.Fatalf("checks = %+v, %v", out, err)
	}
	if _, err := r.s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: suiteRequest(0)}); err != nil {
		t.Fatal(err)
	}
	r.want(r.latest(), api.AgentContextCheckCancelled, "turned off")
	r.s.WithSuiteAgents(func(context.Context, string, string) (agentcontexts.SuiteAgent, error) {
		return agentcontexts.SuiteAgent{Version: 1, Cases: []api.AgentTest{{Name: "main"}}}, nil
	})
	if _, err := r.s.PutTests(ctx, acct, "shop", api.PutAgentContextTestsRequest{Suite: api.AgentContextSuiteRequest{Agent: "triage"}, Automatic: true}); err != nil {
		t.Fatal(err)
	}
	r.s.WithSuiteAgents(func(context.Context, string, string) (agentcontexts.SuiteAgent, error) {
		return agentcontexts.SuiteAgent{}, agentcontexts.ErrSuiteAgent
	})
	r.want(r.push(c2, change), api.AgentContextCheckNeutral, "gone or not released")
}
