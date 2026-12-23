package agentcontexts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func suiteRequest(version int) api.AgentContextSuiteRequest {
	trials := 2
	return api.AgentContextSuiteRequest{Version: version, Checkpoint: "base", Run: []string{"./agent.sh"}, Trials: &trials,
		Tasks: []api.AgentContextSuiteTask{
			{Name: "dialog", Prompt: "Add a confirm dialog.", Check: []string{"npm", "test"}},
			{Name: "toast", Prompt: "Add a toast."},
		}}
}

func TestSuitesCreateShowCancelSweep(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	for i, body := range []string{"Use Dialog.\n", "Use Dialog; never alert().\n"} {
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{"instructions/ui.md": body}), "", i == 0); err != nil {
			t.Fatal(err)
		}
	}
	suite, err := s.CreateSuite(ctx, acct, "frontend", suiteRequest(2))
	if err != nil || suite.State != api.AgentContextSuitePending || suite.BaseVersion != 1 || suite.CandidateVersion != 2 ||
		suite.Runner != api.AgentContextSuiteRunnerCommand || suite.TimeoutSeconds != api.AgentContextSuiteTimeoutDefaultSec ||
		suite.MaxSuccessRateDrop != 0 || len(suite.Tasks) != 2 || suite.Run[0] != "./agent.sh" {
		t.Fatalf("suite = %+v, %v", suite, err)
	}
	got, err := s.Suite(ctx, acct, "frontend", suite.ID)
	if err != nil || len(got.TrialList) != 8 {
		t.Fatalf("suite with trials = %+v, %v", got, err)
	}
	// Arms alternate, every trial has its own run key and its arm's version.
	seen := map[string]bool{}
	for i, tr := range got.TrialList {
		wantArm, wantVersion := api.AgentContextSuiteArmLive, 1
		if i%2 == 1 {
			wantArm, wantVersion = api.AgentContextSuiteArmCandidate, 2
		}
		if tr.N != i+1 || tr.Arm != wantArm || tr.Version != wantVersion || tr.State != api.AgentContextSuiteTrialQueued ||
			tr.RunKey != agentcontexts.SuiteRunKey(suite.ID, i+1) || seen[tr.RunKey] || tr.Task == "" {
			t.Fatalf("trial %d = %+v", i, tr)
		}
		seen[tr.RunKey] = true
	}
	for _, tc := range []struct {
		name string
		req  api.AgentContextSuiteRequest
		want error
	}{
		{"live candidate", suiteRequest(1), agentcontexts.ErrCandidateIsLive},
		{"missing version", suiteRequest(9), agentcontexts.ErrNotFound},
	} {
		if _, err := s.CreateSuite(ctx, acct, "frontend", tc.req); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	var invalid *agentcontext.Problem
	bad := suiteRequest(2)
	bad.Agent = "coder"
	if _, err := s.CreateSuite(ctx, acct, "frontend", bad); !errors.As(err, &invalid) {
		t.Errorf("run and agent err = %v", err)
	}
	// The worker's results: totals per arm leave errors out of the rate.
	for n, state := range map[int]string{1: "passed", 2: "failed", 3: "passed", 4: "error"} {
		if _, err := pool.Exec(ctx, `UPDATE agent_context_suite_trials SET state = $3, outcome = $3, finished_at = now(), input_tokens = 100
			WHERE suite_id = $1 AND n = $2`, suite.ID, n, state); err != nil {
			t.Fatal(err)
		}
	}
	got, err = s.Suite(ctx, acct, "frontend", suite.ID)
	if err != nil || got.Live.Passed != 2 || got.Live.SuccessRate != 100 || got.Live.InputTokens != 200 || got.Candidate.Failed != 1 ||
		got.Candidate.Errors != 1 || got.Candidate.SuccessRate != 0 || got.Candidate.Trials != 2 {
		t.Fatalf("arms = %+v %+v, %v", got.Live, got.Candidate, err)
	}
	// Cancelling a pending suite ends it and its queued trials.
	cancelled, err := s.CancelSuite(ctx, acct, "frontend", suite.ID)
	if err != nil || cancelled.State != api.AgentContextSuiteCancelled || cancelled.FinishedAt == nil || !cancelled.CancelRequested ||
		cancelled.TrialList[7].State != api.AgentContextSuiteTrialCancelled || cancelled.TrialList[0].State != api.AgentContextSuiteTrialPassed {
		t.Fatalf("cancelled = %+v, %v", cancelled, err)
	}
	if _, err := s.CancelSuite(ctx, acct, "frontend", suite.ID); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Errorf("second cancel err = %v", err)
	}
	// A running suite is asked to stop; its worker ends it.
	running, err := s.CreateSuite(ctx, acct, "frontend", suiteRequest(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_context_suites SET state = 'running', started_at = now() WHERE id = $1`, running.ID); err != nil {
		t.Fatal(err)
	}
	if asked, err := s.CancelSuite(ctx, acct, "frontend", running.ID); err != nil || asked.State != api.AgentContextSuiteRunning || !asked.CancelRequested {
		t.Fatalf("running cancel = %+v, %v", asked, err)
	}
	list, err := s.ListSuites(ctx, acct, "frontend")
	if err != nil || len(list) != 2 || list[0].ID != running.ID || list[0].TrialList != nil {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// The daily cap counts every suite started in 24 hours.
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_suites (account_id, package_id, base_version, candidate_version, checkpoint, runner, spec, trials, timeout_seconds, max_success_rate_drop)
		SELECT account_id, package_id, base_version, candidate_version, checkpoint, runner, spec, trials, timeout_seconds, max_success_rate_drop
		  FROM agent_context_suites, generate_series(1, $1) WHERE id = $2`, api.AgentContextSuitesPerDay, suite.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSuite(ctx, acct, "frontend", suiteRequest(2)); !errors.Is(err, agentcontexts.ErrSuitesLimit) {
		t.Errorf("over the daily cap err = %v", err)
	}
	// Finished suites past retention go, with their trials.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_suites SET finished_at = now() - make_interval(days => $2) WHERE id = $1`,
		suite.ID, api.AgentContextSuiteRetentionDays+1); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepSuites(ctx, time.Now(), 100); err != nil || n != 1 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	if _, err := s.Suite(ctx, acct, "frontend", suite.ID); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Errorf("swept suite err = %v", err)
	}
}

func TestSuitePasses(t *testing.T) {
	arm := func(passed, failed int) api.AgentContextSuiteArm {
		return api.AgentContextSuiteArm{Passed: passed, Failed: failed}
	}
	for _, tc := range []struct {
		name            string
		live, candidate api.AgentContextSuiteArm
		drop            int
		want            bool
	}{
		{"equal", arm(3, 1), arm(3, 1), 0, true},
		{"better", arm(2, 2), arm(4, 0), 0, true},
		{"worse", arm(4, 0), arm(3, 1), 0, false},
		{"worse within drop", arm(4, 0), arm(3, 1), 25, true},
		{"worse past drop", arm(4, 0), arm(2, 2), 25, false},
		{"candidate without results", arm(4, 0), arm(0, 0), 100, false},
		{"live without results", arm(0, 0), arm(4, 0), 0, false},
	} {
		if got := agentcontexts.SuitePasses(tc.live, tc.candidate, tc.drop); got != tc.want {
			t.Errorf("%s: pass = %v, want %v", tc.name, got, tc.want)
		}
	}
}
