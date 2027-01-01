// adr: 20261223090000
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	issueApp = "a0000000-0000-4000-8000-000000000001"
	issueOne = "b0000000-0000-4000-8000-000000000001"
	issueTwo = "b0000000-0000-4000-8000-000000000002"
)

// openIssues adds an app with two issues.
func openIssues(t *testing.T) (*pgxpool.Pool, *agents.Store) {
	t.Helper()
	pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, slug) VALUES ('`+issueApp+`', '`+account+`', 'shop');
		INSERT INTO app_issues (id, app_id) VALUES ('`+issueOne+`', '`+issueApp+`'), ('`+issueTwo+`', '`+issueApp+`');`); err != nil {
		t.Fatal(err)
	}
	s := agents.New(pool)
	if _, _, err := s.CreateAgent(ctx, account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	return pool, s
}

func explain(issue string, perDay int) agents.Admission {
	return agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy, Inputs: json.RawMessage(`{"title":"secret text"}`),
		Issue: &agents.IssueLink{AppID: issueApp, IssueID: issue, DeploymentID: "c0000000-0000-4000-8000-000000000001", PerDay: perDay}}
}

func TestIssueRunsOnePerIssueAndDailyLimit(t *testing.T) {
	_, s := openIssues(t)
	ctx := context.Background()
	first, existing, err := s.AdmitRun(ctx, explain(issueOne, 2))
	if err != nil || existing {
		t.Fatalf("first: %v %v", existing, err)
	}
	again, existing, err := s.AdmitRun(ctx, explain(issueOne, 2))
	if err != nil || !existing || again.ID != first.ID {
		t.Fatalf("while one runs: %s %v %v", again.ID, existing, err)
	}
	if _, _, err := s.AdmitRun(ctx, explain(issueTwo, 2)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelRun(ctx, account, first.ID); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, _, err := s.AdmitRun(ctx, explain(issueOne, 2)); !errors.As(err, &limit) || limit.Limit != "IssueExplanationsPerDay" {
		t.Fatalf("third of two: %v", err)
	}
	runs, err := s.IssueRuns(ctx, account, issueApp, []string{issueOne, issueTwo}, "", 10)
	if err != nil || len(runs) != 2 || runs[0].IssueID != issueTwo || runs[1].State != agents.StateCancelled {
		t.Fatalf("runs %+v %v", runs, err)
	}
	for name, got := range map[string]func() ([]agents.IssueRun, error){
		"other account": func() ([]agents.IssueRun, error) {
			return s.IssueRuns(ctx, other, issueApp, []string{issueOne}, first.ID, 1)
		},
		"other issue": func() ([]agents.IssueRun, error) {
			return s.IssueRuns(ctx, account, issueApp, []string{issueTwo}, first.ID, 1)
		},
	} {
		if runs, err := got(); err != nil || len(runs) != 0 {
			t.Errorf("%s: %+v %v", name, runs, err)
		}
	}
}

func TestDeletingAnIssueErasesItsExplanations(t *testing.T) {
	pool, s := openIssues(t)
	ctx := context.Background()
	answer := json.RawMessage(`{"summary":"secret text"}`)
	finish := func(issue string) string {
		run, _, err := s.AdmitRun(ctx, explain(issue, 10))
		if err != nil {
			t.Fatal(err)
		}
		if _, found, err := s.ClaimRun(ctx, "agentd", "tok-"+issue, ttl, maxLive(5)); err != nil || !found {
			t.Fatalf("claim: %v %v", found, err)
		}
		if err := s.MarkRunning(ctx, run.ID, "tok-"+issue, "node", "instance", 1); err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	done := finish(issueOne)
	if err := s.FinishRun(ctx, account, done, "tok-"+issueOne, agents.Finish{State: agents.StateSucceeded, Result: answer, LogTail: "secret text"}); err != nil {
		t.Fatal(err)
	}
	live := finish(issueTwo)
	if _, err := pool.Exec(ctx, `DELETE FROM app_issues`); err != nil {
		t.Fatal(err)
	}
	// The unfinished run is asked to stop, and what it still returns is not kept.
	if err := s.FinishRun(ctx, account, live, "tok-"+issueTwo, agents.Finish{State: agents.StateSucceeded, Result: answer, LogTail: "secret text"}); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"finished": done, "unfinished": live} {
		var kept bool
		var cancelled bool
		if err := pool.QueryRow(ctx, `SELECT r.inputs::text LIKE '%secret%' OR o.result IS NOT NULL OR o.log_tail <> '', r.cancel_requested_at IS NOT NULL
			FROM agent_runs r JOIN agent_run_outputs o ON o.run_id=r.id WHERE r.id=$1`, id).Scan(&kept, &cancelled); err != nil {
			t.Fatal(err)
		}
		if kept || cancelled != (name == "unfinished") {
			t.Errorf("%s run: evidence kept %v, cancel asked %v", name, kept, cancelled)
		}
		if runState(t, s, id).NoResult {
			t.Errorf("%s run: its erased result reads as never written", name)
		}
	}
}

func fix(issue, explanation string, perDay int) agents.Admission {
	a := explain(issue, perDay)
	a.Issue.ExplanationRunID = explanation
	return a
}

func TestIssueFixesAreApartFromExplanations(t *testing.T) {
	_, s := openIssues(t)
	ctx := context.Background()
	explanation, _, err := s.AdmitRun(ctx, explain(issueOne, 1))
	if err != nil {
		t.Fatal(err)
	}
	// The unfinished explanation and its spent limit do not hold the fix back.
	first, existing, err := s.AdmitRun(ctx, fix(issueOne, explanation.ID, 1))
	if err != nil || existing || first.ID == explanation.ID {
		t.Fatalf("fix: %s %v %v", first.ID, existing, err)
	}
	if again, existing, err := s.AdmitRun(ctx, fix(issueOne, explanation.ID, 1)); err != nil || !existing || again.ID != first.ID {
		t.Fatalf("while one runs: %s %v %v", again.ID, existing, err)
	}
	var limit *agents.LimitError
	if _, _, err := s.AdmitRun(ctx, fix(issueTwo, explanation.ID, 1)); !errors.As(err, &limit) || limit.Limit != "IssueFixesPerDay" {
		t.Fatalf("second of one: %v", err)
	}
	both := []string{issueOne, issueTwo}
	fixes, err := s.IssueFixes(ctx, account, issueApp, both, "", 10)
	if err != nil || len(fixes) != 1 || fixes[0].RunID != first.ID || fixes[0].ExplanationRunID != explanation.ID {
		t.Fatalf("fixes %+v %v", fixes, err)
	}
	if runs, err := s.IssueRuns(ctx, account, issueApp, both, "", 10); err != nil || len(runs) != 1 || runs[0].RunID != explanation.ID {
		t.Fatalf("explanations %+v %v", runs, err)
	}
	if runs, err := s.IssueRuns(ctx, account, issueApp, both, first.ID, 1); err != nil || len(runs) != 0 {
		t.Fatalf("a fix read as an explanation: %+v %v", runs, err)
	}
}

func TestIssueFixKeepsItsSourceAndIsClaimedAsOne(t *testing.T) {
	_, s := openIssues(t)
	ctx := context.Background()
	explanation, _, err := s.AdmitRun(ctx, explain(issueOne, 5))
	if err != nil {
		t.Fatal(err)
	}
	claim, found, err := s.ClaimRun(ctx, "agentd", "tok-e", ttl, maxLive(5))
	if err != nil || !found || claim.RunID != explanation.ID || claim.FixesIssue {
		t.Fatalf("explanation claim: %+v %v %v", claim, found, err)
	}
	if _, ok, err := s.DropIssueSource(ctx, claim.RunID, "tok-e"); err != nil || !ok {
		t.Fatalf("an explanation goes on without its source: %v %v", ok, err)
	}
	run, _, err := s.AdmitRun(ctx, fix(issueOne, explanation.ID, 5))
	if err != nil {
		t.Fatal(err)
	}
	claim, found, err = s.ClaimRun(ctx, "agentd", "tok-f", ttl, maxLive(5))
	if err != nil || !found || claim.RunID != run.ID || !claim.FixesIssue {
		t.Fatalf("fix claim: %+v %v %v", claim, found, err)
	}
	if _, ok, err := s.DropIssueSource(ctx, run.ID, "tok-f"); err != nil || ok {
		t.Fatalf("a fix went on without its source: %v %v", ok, err)
	}
}

func TestIssueFixPullRequestIsRecordedOnce(t *testing.T) {
	pool, s := openIssues(t)
	ctx := context.Background()
	explanation, _, err := s.AdmitRun(ctx, explain(issueOne, 5))
	if err != nil {
		t.Fatal(err)
	}
	run, _, err := s.AdmitRun(ctx, fix(issueOne, explanation.ID, 5))
	if err != nil {
		t.Fatal(err)
	}
	const url = "https://github.com/acme/shop/pull/7"
	for range 2 { // Asking again records the same one.
		if err := s.SetIssueFixPullRequest(ctx, account, run.ID, 7, url); err != nil {
			t.Fatal(err)
		}
	}
	for name, set := range map[string]func() error{
		"another pull request": func() error { return s.SetIssueFixPullRequest(ctx, account, run.ID, 8, url) },
		"an explanation":       func() error { return s.SetIssueFixPullRequest(ctx, account, explanation.ID, 7, url) },
		"another account":      func() error { return s.SetIssueFixPullRequest(ctx, other, run.ID, 7, url) },
	} {
		if err := set(); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	fixes, err := s.IssueFixes(ctx, account, issueApp, []string{issueOne}, run.ID, 1)
	if err != nil || len(fixes) != 1 || fixes[0].PullRequestNumber != 7 || fixes[0].PullRequestURL != url {
		t.Fatalf("fixes %+v %v", fixes, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM app_issues`); err != nil {
		t.Fatal(err)
	}
	if err := s.SetIssueFixPullRequest(ctx, account, run.ID, 7, url); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("an erased issue's fix: %v", err)
	}
}
