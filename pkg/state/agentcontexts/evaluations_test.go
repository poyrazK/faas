package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func TestEvaluationsCreateListSweep(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	for i, body := range []string{"Use Dialog.\n", "Use Dialog; never alert().\n"} {
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{"instructions/ui.md": body}), "", i == 0); err != nil {
			t.Fatal(err)
		}
	}
	const aiInt, plainInt = "bbbbbbbb-0000-0000-0000-000000000001", "bbbbbbbb-0000-0000-0000-000000000002"
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai'), ($3, $2, 'stripe', NULL)`,
		aiInt, acct, plainInt); err != nil {
		t.Fatal(err)
	}
	req := api.AgentContextEvaluationRequest{Version: 2, JudgeIntegration: aiInt, JudgeModel: "gpt-4o-mini"}
	e, err := s.CreateEvaluation(ctx, acct, "frontend", req)
	if err != nil || e.State != api.AgentContextEvaluationPending || e.BaseVersion != 1 || e.CandidateVersion != 2 ||
		e.SampleSize != api.AgentContextEvaluationSampleDefault || e.MaxLossRate != api.OutboundAIEvaluationMaxLossRateDefault {
		t.Fatalf("evaluation = %+v, %v", e, err)
	}
	for _, tc := range []struct {
		name string
		req  api.AgentContextEvaluationRequest
		want error
	}{
		{"live candidate", api.AgentContextEvaluationRequest{Version: 1, JudgeIntegration: aiInt, JudgeModel: "m"}, agentcontexts.ErrCandidateIsLive},
		{"missing version", api.AgentContextEvaluationRequest{Version: 9, JudgeIntegration: aiInt, JudgeModel: "m"}, agentcontexts.ErrNotFound},
		{"plain judge", api.AgentContextEvaluationRequest{Version: 2, JudgeIntegration: plainInt, JudgeModel: "m"}, agentcontexts.ErrJudgeUnavailable},
		{"unknown proposal", api.AgentContextEvaluationRequest{Proposal: "cccccccc-0000-0000-0000-000000000001", JudgeIntegration: aiInt, JudgeModel: "m"}, agentcontexts.ErrNotFound},
	} {
		if _, err := s.CreateEvaluation(ctx, acct, "frontend", tc.req); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	var invalid *agentcontext.Problem
	if _, err := s.CreateEvaluation(ctx, acct, "frontend", api.AgentContextEvaluationRequest{Version: 2, Proposal: "x", JudgeIntegration: aiInt, JudgeModel: "m"}); !errors.As(err, &invalid) {
		t.Errorf("version and proposal err = %v", err)
	}
	// A ready proposal names its draft version.
	p, err := s.Propose(ctx, acct, api.PlanPro, "frontend", api.AgentContextProposalRequest{Correction: "Prefer toasts."})
	if err != nil {
		t.Fatal(err)
	}
	byProposal, err := s.CreateEvaluation(ctx, acct, "frontend", api.AgentContextEvaluationRequest{Proposal: p.ID, JudgeIntegration: aiInt, JudgeModel: "m"})
	if err != nil || byProposal.CandidateVersion != *p.Version {
		t.Fatalf("evaluation of proposal = %+v, %v", byProposal, err)
	}
	// outboundd's FinishAgentContextEvaluation.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_evaluations SET state = 'done', pass = true, wins = 3, finished_at = now() WHERE id = $1`, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_evaluation_items (evaluation_id, n, run_key, turn, verdict, candidate_status) VALUES ($1, 1, 'run-1', 2, 'win', 200)`, e.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Evaluation(ctx, acct, "frontend", e.ID)
	if err != nil || got.Pass == nil || !*got.Pass || got.Wins != 3 || len(got.Items) != 1 || got.Items[0].RunKey != "run-1" || got.FinishedAt == nil {
		t.Fatalf("finished evaluation = %+v, %v", got, err)
	}
	list, err := s.ListEvaluations(ctx, acct, "frontend")
	if err != nil || len(list) != 2 || list[0].ID != byProposal.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// The daily cap counts every evaluation started in 24 hours.
	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_evaluations (account_id, package_id, base_version, candidate_version, judge_integration_id, judge_model, sample_size, max_loss_rate)
		SELECT account_id, package_id, base_version, candidate_version, judge_integration_id, judge_model, sample_size, max_loss_rate
		  FROM agent_context_evaluations, generate_series(1, $1) WHERE id = $2`, api.AgentContextEvaluationsPerDay, e.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEvaluation(ctx, acct, "frontend", req); !errors.Is(err, agentcontexts.ErrEvaluationsLimit) {
		t.Fatalf("over the daily cap err = %v", err)
	}
	// Finished evaluations past retention are swept; unfinished ones stay.
	if _, err := pool.Exec(ctx, `UPDATE agent_context_evaluations SET created_at = now() - interval '40 days'`); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepEvaluations(ctx, time.Now(), 100); err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
}

func TestCanaryAssignJudgeEnd(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	for i, body := range []string{"Use Dialog.\n", "Use Dialog; never alert().\n"} {
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{"instructions/ui.md": body}), "", i == 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Canary(ctx, acct, "frontend"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("no canary err = %v", err)
	}
	if _, err := s.PutCanary(ctx, acct, "frontend", api.PutAgentContextCanaryRequest{Version: 1, Percent: 10}); !errors.Is(err, agentcontexts.ErrCandidateIsLive) {
		t.Fatalf("live candidate err = %v", err)
	}
	var invalid *agentcontext.Problem
	if _, err := s.PutCanary(ctx, acct, "frontend", api.PutAgentContextCanaryRequest{Version: 2, Percent: 60}); !errors.As(err, &invalid) {
		t.Fatalf("percent over the cap err = %v", err)
	}
	minRuns := 10
	c, err := s.PutCanary(ctx, acct, "frontend", api.PutAgentContextCanaryRequest{Version: 2, Percent: 50, MinRuns: &minRuns})
	if err != nil || c.State != api.AgentContextCanaryActive || c.BaseVersion != 1 || c.MaxTokensIncreasePercent != api.AgentContextCanaryIncreaseDefault {
		t.Fatalf("canary = %+v, %v", c, err)
	}
	live, ok, err := s.LiveCanary(ctx, acct, "frontend")
	if err != nil || !ok || live.Version != 2 || live.Percent != 50 {
		t.Fatalf("live canary = %+v %v %v", live, ok, err)
	}
	// Runs land sticky on one arm; a pinned version and a read without a
	// run never move.
	arms := map[int]int{}
	for i := range 40 {
		key := fmt.Sprintf("run-%d", i)
		res, err := s.ResolveForRun(ctx, acct, "frontend", 0, key)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := s.ResolveForRun(ctx, acct, "frontend", 0, key)
		if again.Root.Version != res.Root.Version || res.Root.Version != map[bool]int{true: 2, false: 1}[agentcontext.CanaryArm(live, key)] {
			t.Fatalf("run %s resolved v%d then v%d", key, res.Root.Version, again.Root.Version)
		}
		arms[res.Root.Version]++
		if err := s.RecordRead(ctx, acct, key, agentcontexts.ReadEvent{Kind: api.AgentContextEventIndex, Resolution: res}); err != nil {
			t.Fatal(err)
		}
		tokens := int64(100)
		if res.Root.Version == 2 {
			tokens = 200
		}
		if err := s.RecordTurn(ctx, agentcontext.Turn{AccountID: acct, RunKey: key, Source: "header", UsageKnown: true,
			InputTokens: tokens, CostMillicents: 10}); err != nil {
			t.Fatal(err)
		}
	}
	if arms[1] < minRuns || arms[2] < minRuns {
		t.Fatalf("arms = %v; want both at least %d of 40", arms, minRuns)
	}
	if res, _ := s.ResolveForRun(ctx, acct, "frontend", 1, "run-1"); res.Root.Version != 1 {
		t.Fatalf("pinned version moved to v%d", res.Root.Version)
	}
	got, err := s.Canary(ctx, acct, "frontend")
	if err != nil || got.Live == nil || got.Candidate == nil || got.Live.Runs != int64(arms[1]) || got.Candidate.Runs != int64(arms[2]) ||
		*got.Candidate.TokensPerRun != 200 || !got.OutcomesMissing {
		t.Fatalf("canary arms = %+v / %+v, %v", got.Live, got.Candidate, err)
	}
	// Twice the tokens per run is over the 25% default: rolled back.
	if n, err := s.JudgeCanaries(ctx, 10); err != nil || n != 1 {
		t.Fatalf("rolled back %d, %v", n, err)
	}
	got, _ = s.Canary(ctx, acct, "frontend")
	if got.State != api.AgentContextCanaryRolledBack || got.Reason != api.AgentContextCanaryReasonTokens || got.DecidedAt == nil {
		t.Fatalf("judged canary = %+v", got)
	}
	if _, ok, _ := s.LiveCanary(ctx, acct, "frontend"); ok {
		t.Fatal("a rolled-back canary still assigns runs")
	}
	// A new canary stops when its owner stops it, and ends when live moves.
	if _, err := s.PutCanary(ctx, acct, "frontend", api.PutAgentContextCanaryRequest{Version: 2, Percent: 5}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.StopCanary(ctx, acct, "frontend"); err != nil || got.State != api.AgentContextCanaryStopped {
		t.Fatalf("stopped = %+v, %v", got, err)
	}
	if _, err := s.StopCanary(ctx, acct, "frontend"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("stop without an active canary err = %v", err)
	}
	if _, err := s.PutCanary(ctx, acct, "frontend", api.PutAgentContextCanaryRequest{Version: 2, Percent: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetLive(ctx, acct, "frontend", 2); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Canary(ctx, acct, "frontend"); got.State != api.AgentContextCanaryEnded {
		t.Fatalf("canary after promotion = %+v", got)
	}
	var active int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_context_canaries WHERE state = 'active'`).Scan(&active); err != nil || active != 0 {
		t.Fatalf("active canaries = %d, %v", active, err)
	}
}
