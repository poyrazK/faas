package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const suggestAI = "bbbbbbbb-0000-0000-0000-000000000007"

func price(_ context.Context, _, _, model string) (int64, int64, bool) {
	return 300_000, 1_500_000, model == "priced"
}

// adr: 20261218233807
func TestSuggestedFixesFromEvidenceToPromotion(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'ai', 'anthropic')`, suggestAI, acct)
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"instructions/ui.md": "Use Dialog.\n", "knowledge/nav.md": "drawer\n",
		"rules/sql.md": "---\npaths: ['*.sql']\n---\nUpper case.\n"}), "", true); err != nil {
		t.Fatal(err)
	}
	res, err := s.Resolve(ctx, acct, "frontend", 1)
	if err != nil {
		t.Fatal(err)
	}
	req := api.AgentContextSuggestionRequest{Integration: suggestAI, Model: "priced"}
	run := func(key, result, note string) {
		t.Helper()
		if err := s.RecordRead(ctx, acct, key, agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: res, Package: "frontend", Version: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetOutcome(ctx, acct, key, api.AgentContextOutcomeRequest{Result: result, Note: note}); err != nil {
			t.Fatal(err)
		}
	}
	run("ok", "success", "fine")
	run("silent", "failure", "")
	if _, err := s.Suggest(ctx, acct, "frontend", req, price); !errors.Is(err, agentcontexts.ErrNoEvidence) {
		t.Fatalf("no evidence err = %v", err)
	}
	run("alert-1", "failure", "used alert()")
	// A hosted agent's outcome has no reason; its run does.
	hosted := "cccccccc-0000-0000-0000-000000000001"
	exec(`INSERT INTO agent_runs (id, account_id, state, outcome_message) VALUES ($1, $2, 'failed', 'the check found alert()')`, hosted, acct)
	run("agent-run:"+hosted, "failure", "agent run failed")
	if _, err := s.RecordNeed(ctx, acct, "ok", "", api.AgentContextNeedRequest{Topic: "Refund policy", Question: "How long?"}); err != nil {
		t.Fatal(err)
	}

	estimate := req
	estimate.DryRun = true
	est, err := s.Suggest(ctx, acct, "frontend", estimate, price)
	if err != nil || est.ID != "" || est.State != "estimate" || est.Failures != 2 || est.Questions != 1 || est.TestCalls != 0 ||
		est.Estimate.UnexplainedFailures != 1 || est.Estimate.ModelCallsMax != 4 || est.Estimate.CostMillicentsMax == nil {
		t.Fatalf("estimate = %+v, %v", est, err)
	}
	exec(`INSERT INTO agent_context_turns (run_id, n, usage_known, input_tokens, cached_input_tokens, output_tokens, cost_millicents, content_kept, segments)
		SELECT id, 1, true, 1000, 0, 100, 40, true, '[]' FROM agent_context_runs WHERE run_key IN ('ok', 'alert-1')`)
	more, err := s.Suggest(ctx, acct, "frontend", estimate, price)
	if err != nil || more.TestCalls != 2 || more.Estimate.ModelCallsMax != 16 || *more.Estimate.CostMillicentsMax <= *est.Estimate.CostMillicentsMax+3*2*40 {
		t.Fatalf("estimate with tests = %+v %+v, %v", more, more.Estimate, err)
	}
	estimate.Model = "unpriced"
	if e, err := s.Suggest(ctx, acct, "frontend", estimate, price); err != nil || e.Estimate.CostMillicentsMax != nil {
		t.Fatalf("unpriced estimate = %+v, %v", e.Estimate, err)
	}

	started, err := s.Suggest(ctx, acct, "frontend", req, price)
	if err != nil || started.State != "running" || started.TestCalls != 2 {
		t.Fatalf("started = %+v, %v", started, err)
	}
	if _, err := s.Suggest(ctx, acct, "frontend", req, price); !errors.Is(err, agentcontexts.ErrSuggestionRunning) {
		t.Fatalf("second request err = %v", err)
	}
	var evidence string
	if err := pool.QueryRow(ctx, `SELECT evidence::text FROM agent_context_suggestions WHERE id = $1`, started.ID).Scan(&evidence); err != nil ||
		!strings.Contains(evidence, "the check found alert()") || strings.Contains(evidence, "silent") {
		t.Fatalf("evidence = %s, %v", evidence, err)
	}

	// outboundd answers with three fixes: in a pinned file, in a file that is
	// only read, and in a rule.
	exec(`UPDATE agent_context_suggestions SET state = 'answered', drafts = $2 WHERE id = $1`, started.ID,
		`[{"reason":"two runs used alert()","correction":"Never use alert().","path":"instructions/ui.md","runs":["alert-1"],"topics":["refund policy"]},
		  {"reason":"","correction":"The drawer closes.","path":"knowledge/nav.md","runs":["alert-1"],"topics":[]},
		  {"reason":"","correction":"Name the columns.","path":"rules/sql.md","runs":["alert-1"],"topics":[]}]`)
	if _, err := s.MaterializeSuggestions(ctx, 10); err != nil {
		t.Fatal(err)
	}
	read := func() api.AgentContextSuggestion {
		t.Helper()
		out, err := s.Suggestion(ctx, acct, "frontend", started.ID)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := read()
	if got.State != "done" || len(got.Fixes) != 3 || got.Fixes[0].Proposal.Status != "drafting" || !got.Fixes[0].TestPending || got.Fixes[0].Proposal.RunKey != "alert-1" {
		t.Fatalf("proposed = %+v", got)
	}
	draft := func(proposal, path, before, line string) {
		t.Helper()
		exec(`UPDATE agent_context_proposals SET status = 'drafted', draft_diff = $2 WHERE id = $1`, proposal,
			fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -1 +1,2 @@\n %s\n+%s\n", path, path, before, line))
	}
	draft(got.Fixes[0].Proposal.ID, "instructions/ui.md", "Use Dialog.", "Never use alert().")
	draft(got.Fixes[1].Proposal.ID, "knowledge/nav.md", "drawer", "The drawer closes.")
	exec(`UPDATE agent_context_proposals SET status = 'drafted', draft_diff = $2 WHERE id = $1`, got.Fixes[2].Proposal.ID,
		"--- a/rules/sql.md\n+++ b/rules/sql.md\n@@ -4 +4,2 @@\n Upper case.\n+Name the columns.\n")
	if _, err := s.MaterializeDrafts(ctx, 10); err != nil {
		t.Fatal(err)
	}
	for range 2 { // A second pass starts nothing again.
		if _, err := s.MaterializeSuggestions(ctx, 10); err != nil {
			t.Fatal(err)
		}
	}
	got = read()
	injected, other := got.Fixes[0], got.Fixes[1]
	if injected.Test == nil || injected.Test.SampleSize != 2 || injected.Test.JudgeModel != "priced" || !injected.TestPending ||
		other.Test != nil || other.TestPending || other.TestError != "agent_context_test_not_injected" {
		t.Fatalf("tests = %+v / %+v", injected, other)
	}
	if rule := got.Fixes[2]; rule.Test == nil || !rule.TestPending || rule.TestError != "" {
		t.Fatalf("a fix of a rule is not tested: %+v", rule)
	}
	if list, err := s.ListEvaluations(ctx, acct, "frontend"); err != nil || len(list) != 2 {
		t.Fatalf("evaluations = %+v, %v", list, err)
	}

	// Accepting one makes the other stale; it is drafted again on the new
	// live version. The question the accepted fix was about is answered.
	if _, err := s.RedraftProposal(ctx, acct, "frontend", other.Proposal.ID); !errors.Is(err, agentcontexts.ErrProposalState) {
		t.Fatalf("redraft of a fresh proposal err = %v", err)
	}
	if _, err := s.PromoteProposal(ctx, acct, "frontend", injected.Proposal.ID); err != nil {
		t.Fatal(err)
	}
	if open, err := s.ListNeeds(ctx, acct, ""); err != nil || len(open) != 0 {
		t.Fatalf("open needs = %+v, %v", open, err)
	}
	if _, err := s.PromoteProposal(ctx, acct, "frontend", other.Proposal.ID); !errors.Is(err, agentcontexts.ErrProposalStale) {
		t.Fatalf("stale promote err = %v", err)
	}
	again, err := s.RedraftProposal(ctx, acct, "frontend", other.Proposal.ID)
	if err != nil || again.Status != "drafting" || again.BaseVersion != *injected.Proposal.Version || again.Correction != "The drawer closes." {
		t.Fatalf("redraft = %+v, %v", again, err)
	}
	if got = read(); got.Fixes[1].Proposal.ID != again.ID || !got.Fixes[1].TestPending || got.Fixes[1].TestError != "" {
		t.Fatalf("redrafted fix = %+v", got.Fixes[1])
	}
	if old, err := s.Proposal(ctx, acct, "frontend", other.Proposal.ID); err != nil || old.Status != "discarded" {
		t.Fatalf("old proposal = %+v, %v", old, err)
	}
	if err := pool.QueryRow(ctx, `SELECT evidence::text FROM agent_context_suggestions WHERE id = $1`, started.ID).Scan(&evidence); err != nil || evidence != "{}" {
		t.Fatalf("evidence kept after the request ended: %s, %v", evidence, err)
	}
}

func TestSuggestRefusals(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "big", map[string]string{
		"knowledge/a.md": strings.Repeat("a", api.AgentContextDraftInputMaxBytes+1)}), "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'ai', 'anthropic')`, suggestAI, acct); err != nil {
		t.Fatal(err)
	}
	ask := func(account, name, integration string) error {
		_, err := s.Suggest(ctx, account, name, api.AgentContextSuggestionRequest{Integration: integration, Model: "m"}, price)
		return err
	}
	for name, tc := range map[string]struct{ got, want error }{
		"too large":       {ask(acct, "big", suggestAI), agentcontexts.ErrPackageTooLarge},
		"no package":      {ask(acct, "ghost", suggestAI), agentcontexts.ErrNotFound},
		"other account":   {ask(other, "big", suggestAI), agentcontexts.ErrNotFound},
		"no integration":  {ask(acct, "big", "nope"), agentcontexts.ErrDraftWithUnavailable},
		"not the account": {ask(acct, "big", acct), agentcontexts.ErrDraftWithUnavailable},
	} {
		if !errors.Is(tc.got, tc.want) {
			t.Errorf("%s err = %v", name, tc.got)
		}
	}
	six := 6
	if _, err := s.Suggest(ctx, acct, "big", api.AgentContextSuggestionRequest{Integration: suggestAI, Model: "m", MaxFixes: &six}, price); err == nil {
		t.Error("6 fixes were accepted")
	}
}

// A fix whose test cannot start holds up nobody, replicas start a test once,
// and a fix is only tested while it can still be accepted.
// adr: 20261218233807
func TestFixTestsStartOnceAndIndependently(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'ai', 'anthropic')`, suggestAI, acct)
	push := func(name string, files map[string]string, live bool) {
		t.Helper()
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, name, files), "", live); err != nil {
			t.Fatal(err)
		}
	}
	// ready stores a request whose one fix is drafted as version 2.
	ready := func(name string, files map[string]string) string {
		t.Helper()
		push(name, files, true)
		changed := map[string]string{}
		for p, body := range files {
			changed[p] = body
		}
		changed["instructions/a.md"] = "B.\n"
		push(name, changed, false)
		var request string
		if err := pool.QueryRow(ctx, `WITH pkg AS (SELECT id FROM agent_context_packages WHERE name = $3),
			p AS (INSERT INTO agent_context_proposals (account_id, package_id, base_version, version, status, correction, path)
				SELECT $1, id, 1, 2, 'ready', 'Say B.', 'instructions/a.md' FROM pkg RETURNING id),
			sg AS (INSERT INTO agent_context_suggestions (account_id, package_id, base_version, integration_id, model, fixes_max, test_samples, failures, questions, evidence, state, finished_at)
				SELECT $1, id, 1, $2, 'm', 1, 2, 1, 1, '{}', 'done', now() FROM pkg RETURNING id),
			f AS (INSERT INTO agent_context_suggestion_fixes (suggestion_id, n, proposal_id, topics) SELECT sg.id, 1, p.id, '{refund policy}' FROM sg, p)
			SELECT id::text FROM sg`, acct, suggestAI, name).Scan(&request); err != nil {
			t.Fatal(err)
		}
		return request
	}
	fix := func(name, request string) api.AgentContextSuggestedFix {
		t.Helper()
		out, err := s.Suggestion(ctx, acct, name, request)
		if err != nil || len(out.Fixes) != 1 {
			t.Fatalf("%s = %+v, %v", name, out, err)
		}
		return out.Fixes[0]
	}
	file := map[string]string{"instructions/a.md": "A.\n"}
	push("dep", map[string]string{"knowledge/d.md": "D.\n"}, true)
	broken := ready("broken", map[string]string{"instructions/a.md": "A.\n", "context.yaml": "requires: [dep@live]\n"})
	stale := ready("moved", file)
	healthy := ready("healthy", file)
	if err := s.Delete(ctx, acct, "dep"); err != nil {
		t.Fatal(err)
	}
	push("moved", map[string]string{"instructions/a.md": "C.\n"}, true)

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := s.MaterializeSuggestions(ctx, 10); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if f := fix("broken", broken); f.Test != nil || f.TestPending || f.TestError != "agent_context_dependency_not_found" {
		t.Errorf("unresolvable = %+v", f)
	}
	if f := fix("moved", stale); f.Test != nil || f.TestPending || f.TestError != "agent_context_proposal_stale" {
		t.Errorf("stale = %+v", f)
	}
	list, err := s.ListEvaluations(ctx, acct, "healthy")
	if f := fix("healthy", healthy); err != nil || len(list) != 1 || f.Test == nil || f.Test.ID != list[0].ID {
		t.Errorf("healthy = %+v, evaluations %+v, %v", f, list, err)
	}

	// Automatic tests leave evaluations to the customer.
	for range api.AgentContextEvaluationsPerDay - api.AgentContextSuggestEvaluationsKept - 1 {
		if _, err := s.CreateEvaluation(ctx, acct, "healthy", api.AgentContextEvaluationRequest{Version: 2, JudgeIntegration: suggestAI, JudgeModel: "m"}); err != nil {
			t.Fatal(err)
		}
	}
	late := ready("late", file)
	if _, err := s.MaterializeSuggestions(ctx, 10); err != nil {
		t.Fatal(err)
	}
	if f := fix("late", late); f.Test != nil || f.TestError != "agent_context_evaluations_limit" {
		t.Errorf("late = %+v", f)
	}
	if _, err := s.CreateEvaluation(ctx, acct, "late", api.AgentContextEvaluationRequest{Version: 2, JudgeIntegration: suggestAI, JudgeModel: "m"}); err != nil {
		t.Errorf("the customer's own evaluation: %v", err)
	}

	// Accepting a fix answers the questions of its package's runs only.
	for _, name := range []string{"late", "healthy"} {
		res, err := s.Resolve(ctx, acct, name, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.RecordRead(ctx, acct, "run-"+name, agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: res, Package: name, Version: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordNeed(ctx, acct, "run-"+name, "", api.AgentContextNeedRequest{Topic: "Refund policy", Question: "How long?"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PromoteProposal(ctx, acct, "late", fix("late", late).Proposal.ID); err != nil {
		t.Fatal(err)
	}
	var open string
	if err := pool.QueryRow(ctx, `SELECT string_agg(run_key, ',') FROM agent_context_needs WHERE status = 'open'`).Scan(&open); err != nil || open != "run-healthy" {
		t.Errorf("open needs of %q, %v", open, err)
	}
}
